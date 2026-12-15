// Package webauth authenticates the caller of the web-api (issue #369): the
// portal signs every gRPC call with a short-lived HMAC assertion carried in the
// `authorization: Bearer <token>` metadata, and a gRPC interceptor checks it.
//
// The token has the same shape as the portal's play-code assertion
// (internal/playcode): base64url(JSON claims) "." base64url(HMAC-SHA256(secret,
// Label + payload)), a lifetime of at most a minute and a single-use jti. A
// different Label and a separate secret keep the two kinds of token from ever
// being accepted in each other's place.
//
// The interceptor has three modes, so the rollout can be staged without
// breaking the portal:
//
//   - off (default): nothing is checked; the service behaves as before;
//   - warn: every call is checked, failures are only logged;
//   - enforce: a call without a valid assertion is refused with
//     codes.Unauthenticated.
package webauth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/jeanluca/w2pp-openwyd/internal/playcode"
)

const (
	// Label domain-separates the web-api assertion from the play-code
	// assertion and the web client's play ticket, which share the format.
	Label = "wyd-web-api.v1."
	// MinSecretLength is the minimum W2PP_WEB_AUTH_SECRET length, the same
	// floor as the play-code secret.
	MinSecretLength = playcode.MinSecretLength
	// MaxLife is the longest lifetime (exp - iat) an assertion may claim. The
	// portal mints one per call, so it only has to cover the round-trip.
	MaxLife = 60 * time.Second

	metadataKey     = "authorization"
	bearerPrefix    = "bearer "
	maxTokenBytes   = 2048
	clockSkew       = 30 * time.Second
	maxSeen         = 1 << 16
	minJtiLen       = 16
	maxJtiLen       = 64
	unauthenticated = "unauthenticated"
)

// Mode is how the interceptor treats the assertion.
type Mode int

const (
	// ModeOff checks nothing (the default, the behaviour before #369).
	ModeOff Mode = iota
	// ModeWarn checks every call and only logs the failures.
	ModeWarn
	// ModeEnforce refuses calls without a valid assertion.
	ModeEnforce
)

// ParseMode reads the -web-auth value: off, warn or enforce (case-insensitive;
// empty is off).
func ParseMode(s string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "off":
		return ModeOff, nil
	case "warn":
		return ModeWarn, nil
	case "enforce":
		return ModeEnforce, nil
	}
	return ModeOff, fmt.Errorf("web-auth: unknown mode %q (want off, warn or enforce)", s)
}

func (m Mode) String() string {
	switch m {
	case ModeWarn:
		return "warn"
	case ModeEnforce:
		return "enforce"
	}
	return "off"
}

// Claims is the portal's signed statement about one call. Mth binds the token
// to the gRPC method it was minted for (e.g. "/web.v1.NpcAdminService/UpsertNpc").
// AccountID and ModeratorID are optional: the portal sets them when the call
// is made on behalf of a signed-in player or moderator; 0 means absent.
type Claims struct {
	Iat         int64  `json:"iat"`
	Exp         int64  `json:"exp"`
	Jti         string `json:"jti"`
	Mth         string `json:"mth"`
	AccountID   int64  `json:"account_id,omitempty"`
	ModeratorID int64  `json:"moderator_id,omitempty"`
}

// Sign encodes claims in the assertion format. The portal does the same with
// node:crypto; it lives here for tests and tooling.
func Sign(secret []byte, c Claims) string {
	b, err := json.Marshal(c)
	if err != nil {
		panic(err) // Claims holds only strings and ints
	}
	payload := base64.RawURLEncoding.EncodeToString(b)
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac(secret, payload))
}

func mac(secret []byte, payload string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(Label + payload))
	return m.Sum(nil)
}

// Verifier checks assertions and refuses a jti seen before. It is safe for
// concurrent use.
type Verifier struct {
	secret []byte
	now    func() time.Time

	mu   sync.Mutex
	seen map[string]time.Time // jti -> expiry
}

// NewVerifier returns a Verifier, or an error when the secret is too short.
func NewVerifier(secret string) (*Verifier, error) {
	if len(secret) < MinSecretLength {
		return nil, fmt.Errorf("web-auth: secret must have at least %d characters", MinSecretLength)
	}
	return &Verifier{secret: []byte(secret), now: time.Now, seen: map[string]time.Time{}}, nil
}

// Verify validates an assertion minted for method and consumes its jti. The
// error text is safe to log; the token itself never is.
func (v *Verifier) Verify(token, method string) (Claims, error) {
	if token == "" {
		return Claims{}, errors.New("missing assertion")
	}
	if len(token) > maxTokenBytes {
		return Claims{}, errors.New("oversized assertion")
	}
	payload, sig, ok := strings.Cut(token, ".")
	if !ok || strings.Contains(sig, ".") {
		return Claims{}, errors.New("malformed assertion")
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, mac(v.secret, payload)) {
		return Claims{}, errors.New("bad signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	var c Claims
	if err != nil || json.Unmarshal(raw, &c) != nil {
		return Claims{}, errors.New("malformed payload")
	}
	now := v.now()
	switch {
	case c.Mth != method:
		return Claims{}, errors.New("wrong method")
	case len(c.Jti) < minJtiLen || len(c.Jti) > maxJtiLen:
		return Claims{}, errors.New("bad jti")
	case c.AccountID < 0 || c.ModeratorID < 0:
		return Claims{}, errors.New("bad subject")
	case c.Exp <= c.Iat || time.Duration(c.Exp-c.Iat)*time.Second > MaxLife:
		return Claims{}, errors.New("bad lifetime")
	case now.Add(clockSkew).Unix() < c.Iat:
		return Claims{}, errors.New("issued in the future")
	case now.Add(-clockSkew).Unix() >= c.Exp:
		return Claims{}, errors.New("expired")
	}

	v.mu.Lock()
	defer v.mu.Unlock()
	if _, used := v.seen[c.Jti]; used {
		return Claims{}, errors.New("replayed")
	}
	if len(v.seen) >= maxSeen {
		for jti, exp := range v.seen {
			if now.Add(-clockSkew).After(exp) {
				delete(v.seen, jti)
			}
		}
		if len(v.seen) >= maxSeen {
			return Claims{}, errors.New("replay cache full")
		}
	}
	v.seen[c.Jti] = time.Unix(c.Exp, 0)
	return c, nil
}

type ctxKey struct{}

// WithClaims returns ctx carrying c (used by the interceptor and by tests).
func WithClaims(ctx context.Context, c Claims) context.Context {
	return context.WithValue(ctx, ctxKey{}, c)
}

// ClaimsFrom returns the verified claims of the call, if any. In mode off, or
// in warn when the assertion failed, there are none.
func ClaimsFrom(ctx context.Context) (Claims, bool) {
	c, ok := ctx.Value(ctxKey{}).(Claims)
	return c, ok
}

// AccountID returns the account the portal signed the call for, if any.
func AccountID(ctx context.Context) (int64, bool) {
	c, ok := ClaimsFrom(ctx)
	if !ok || c.AccountID == 0 {
		return 0, false
	}
	return c.AccountID, true
}

// ModeratorID returns the moderator the portal signed the call for, if any.
func ModeratorID(ctx context.Context) (int64, bool) {
	c, ok := ClaimsFrom(ctx)
	if !ok || c.ModeratorID == 0 {
		return 0, false
	}
	return c.ModeratorID, true
}

// Guard is the interceptor pair. Build it with New.
type Guard struct {
	mode     Mode
	verifier *Verifier
	logger   *slog.Logger
}

// New returns a Guard. Mode off needs no secret (it is ignored); warn and
// enforce need one of at least MinSecretLength characters.
func New(mode Mode, secret string, logger *slog.Logger) (*Guard, error) {
	if logger == nil {
		logger = slog.Default()
	}
	g := &Guard{mode: mode, logger: logger}
	if mode == ModeOff {
		return g, nil
	}
	v, err := NewVerifier(secret)
	if err != nil {
		return nil, err
	}
	g.verifier = v
	return g, nil
}

// Mode reports the configured mode.
func (g *Guard) Mode() Mode { return g.mode }

// check runs the assertion check for one call and returns the context the
// handler should see, or a gRPC error to return instead.
func (g *Guard) check(ctx context.Context, method string) (context.Context, error) {
	if g.mode == ModeOff {
		return ctx, nil
	}
	claims, err := g.verifier.Verify(bearer(ctx), method)
	if err == nil {
		return WithClaims(ctx, claims), nil
	}
	attrs := []any{"method", method, "reason", err.Error(), "mode", g.mode.String()}
	if p, ok := peer.FromContext(ctx); ok && p.Addr != nil {
		attrs = append(attrs, "peer", p.Addr.String())
	}
	if g.mode == ModeWarn {
		g.logger.Warn("web-auth: call without a valid assertion (allowed in warn mode)", attrs...)
		return ctx, nil
	}
	g.logger.Warn("web-auth: call refused", attrs...)
	return nil, status.Error(codes.Unauthenticated, unauthenticated)
}

// bearer returns the token of the first "authorization: Bearer …" metadata.
func bearer(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	for _, v := range md.Get(metadataKey) {
		if len(v) > len(bearerPrefix) && strings.EqualFold(v[:len(bearerPrefix)], bearerPrefix) {
			return strings.TrimSpace(v[len(bearerPrefix):])
		}
	}
	return ""
}

// Unary is the grpc.UnaryServerInterceptor.
func (g *Guard) Unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	ctx, err := g.check(ctx, info.FullMethod)
	if err != nil {
		return nil, err
	}
	return handler(ctx, req)
}

// Stream is the grpc.StreamServerInterceptor. web.v1 has no streaming RPC
// today; this keeps a future one from slipping past the check.
func (g *Guard) Stream(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	ctx, err := g.check(ss.Context(), info.FullMethod)
	if err != nil {
		return err
	}
	return handler(srv, &wrappedStream{ServerStream: ss, ctx: ctx})
}

type wrappedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (w *wrappedStream) Context() context.Context { return w.ctx }

// ServerOptions returns the interceptor options to pass to grpc.NewServer.
func (g *Guard) ServerOptions() []grpc.ServerOption {
	return []grpc.ServerOption{grpc.UnaryInterceptor(g.Unary), grpc.StreamInterceptor(g.Stream)}
}
