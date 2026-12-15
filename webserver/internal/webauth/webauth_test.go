package webauth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/jeanluca/w2pp-openwyd/internal/playcode"
)

const (
	testSecret = "wyd-web-api-test-secret-0123456789abcdef"
	testMethod = "/web.v1.NpcAdminService/UpsertNpc"
)

var t0 = time.Unix(1790000000, 0)

func claimsAt(at time.Time, jti string) Claims {
	return Claims{Iat: at.Unix(), Exp: at.Unix() + 30, Jti: jti, Mth: testMethod, AccountID: 7, ModeratorID: 3}
}

func sign(c Claims) string { return Sign([]byte(testSecret), c) }

func verifierAt(t *testing.T, at time.Time) *Verifier {
	t.Helper()
	v, err := NewVerifier(testSecret)
	if err != nil {
		t.Fatalf("NewVerifier: %v", err)
	}
	v.now = func() time.Time { return at }
	return v
}

func TestParseMode(t *testing.T) {
	for in, want := range map[string]Mode{"": ModeOff, "off": ModeOff, "WARN": ModeWarn, " enforce ": ModeEnforce} {
		got, err := ParseMode(in)
		if err != nil || got != want {
			t.Errorf("ParseMode(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := ParseMode("on"); err == nil {
		t.Error(`ParseMode("on") accepted an unknown mode`)
	}
}

func TestNewVerifierRejectsShortSecret(t *testing.T) {
	if _, err := NewVerifier(strings.Repeat("x", MinSecretLength-1)); err == nil {
		t.Fatal("NewVerifier accepted a short secret")
	}
}

func TestVerify(t *testing.T) {
	v := verifierAt(t, t0.Add(5*time.Second))
	c, err := v.Verify(sign(claimsAt(t0, "0123456789abcdef-valid")), testMethod)
	if err != nil || c.AccountID != 7 || c.ModeratorID != 3 {
		t.Fatalf("Verify(valid) = %+v, %v", c, err)
	}

	ok := claimsAt(t0, "0123456789abcdef-case")
	with := func(f func(*Claims)) string { c := ok; f(&c); return sign(c) }
	cases := []struct {
		name, token, method, want string
	}{
		{"empty", "", testMethod, "missing"},
		{"oversized", strings.Repeat("a", maxTokenBytes+1), testMethod, "oversized"},
		{"no dot", "abc", testMethod, "malformed"},
		{"wrong secret", Sign([]byte("another-secret-0123456789abcdef-xyz"), ok), testMethod, "bad signature"},
		{"tampered payload", "x" + sign(ok), testMethod, "bad signature"},
		{"play-code label", playCodeLabelled(ok), testMethod, "bad signature"},
		{"other method", sign(ok), "/web.v1.RankingWebService/ListExpRanking", "wrong method"},
		{"short jti", with(func(c *Claims) { c.Jti = "short" }), testMethod, "bad jti"},
		{"negative account", with(func(c *Claims) { c.AccountID = -1 }), testMethod, "bad subject"},
		{"long life", with(func(c *Claims) { c.Exp = c.Iat + int64(MaxLife/time.Second) + 1 }), testMethod, "bad lifetime"},
		{"exp before iat", with(func(c *Claims) { c.Exp = c.Iat }), testMethod, "bad lifetime"},
		{"future", with(func(c *Claims) { c.Iat += 120; c.Exp += 120 }), testMethod, "future"},
		{"expired", with(func(c *Claims) { c.Iat -= 120; c.Exp -= 120 }), testMethod, "expired"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := verifierAt(t, t0.Add(5*time.Second)).Verify(tc.token, tc.method)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Verify = %v; want error containing %q", err, tc.want)
			}
		})
	}
}

// playCodeLabelled MACs the payload with the play-code label under the same
// secret: a play-code-style assertion must never pass as a web-api one.
func playCodeLabelled(c Claims) string {
	payload, _, _ := strings.Cut(sign(c), ".")
	m := hmac.New(sha256.New, []byte(testSecret))
	m.Write([]byte(playcode.AssertionLabel + payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func TestVerifyRefusesReplay(t *testing.T) {
	v := verifierAt(t, t0.Add(time.Second))
	tok := sign(claimsAt(t0, "0123456789abcdef-replay"))
	if _, err := v.Verify(tok, testMethod); err != nil {
		t.Fatalf("first Verify: %v", err)
	}
	if _, err := v.Verify(tok, testMethod); err == nil || !strings.Contains(err.Error(), "replayed") {
		t.Fatalf("second Verify = %v; want replayed", err)
	}
}

func TestVerifyPrunesReplayCache(t *testing.T) {
	v := verifierAt(t, t0)
	for i := 0; i < maxSeen; i++ {
		v.seen[fmt.Sprintf("old-%d", i)] = t0.Add(-time.Hour)
	}
	if _, err := v.Verify(sign(claimsAt(t0, "0123456789abcdef-fresh")), testMethod); err != nil {
		t.Fatalf("Verify with a cache full of expired jtis: %v", err)
	}
	if len(v.seen) != 1 {
		t.Fatalf("cache holds %d entries after pruning; want 1", len(v.seen))
	}
}

// guardAt builds a Guard whose verifier clock is pinned to at, with its log
// captured in buf.
func guardAt(t *testing.T, mode Mode, at time.Time) (*Guard, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	g, err := New(mode, testSecret, slog.New(slog.NewTextHandler(&buf, nil)))
	if err != nil {
		t.Fatalf("New(%v): %v", mode, err)
	}
	if g.verifier != nil {
		g.verifier.now = func() time.Time { return at }
	}
	return g, &buf
}

func incoming(token string) context.Context {
	ctx := peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{IP: net.IPv4(203, 0, 113, 9), Port: 4242}})
	if token == "" {
		return ctx
	}
	return metadata.NewIncomingContext(ctx, metadata.Pairs("authorization", "Bearer "+token))
}

// call runs the unary interceptor and reports whether the handler ran and the
// claims it saw.
func call(g *Guard, ctx context.Context) (ran bool, seen Claims, hasClaims bool, err error) {
	_, err = g.Unary(ctx, nil, &grpc.UnaryServerInfo{FullMethod: testMethod}, func(ctx context.Context, _ any) (any, error) {
		ran = true
		seen, hasClaims = ClaimsFrom(ctx)
		return nil, nil
	})
	return ran, seen, hasClaims, err
}

func TestNewNeedsSecretOutsideOff(t *testing.T) {
	if _, err := New(ModeOff, "", nil); err != nil {
		t.Fatalf("New(off, no secret): %v", err)
	}
	for _, m := range []Mode{ModeWarn, ModeEnforce} {
		if _, err := New(m, "short", nil); err == nil {
			t.Errorf("New(%v, short secret) succeeded", m)
		}
	}
}

func TestUnaryModes(t *testing.T) {
	at := t0.Add(time.Second)
	expired := sign(Claims{Iat: t0.Unix() - 300, Exp: t0.Unix() - 270, Jti: "0123456789abcdef-old", Mth: testMethod})
	forged := Sign([]byte("another-secret-0123456789abcdef-xyz"), claimsAt(t0, "0123456789abcdef-forged"))

	t.Run("off passes everything without claims", func(t *testing.T) {
		g, buf := guardAt(t, ModeOff, at)
		for _, tok := range []string{"", forged, sign(claimsAt(t0, "0123456789abcdef-off"))} {
			ran, _, has, err := call(g, incoming(tok))
			if !ran || has || err != nil {
				t.Fatalf("off: ran=%v claims=%v err=%v", ran, has, err)
			}
		}
		if buf.Len() != 0 {
			t.Fatalf("off logged: %s", buf)
		}
	})

	for _, mode := range []Mode{ModeWarn, ModeEnforce} {
		t.Run(mode.String()+" valid token exposes claims", func(t *testing.T) {
			g, buf := guardAt(t, mode, at)
			ran, c, has, err := call(g, incoming(sign(claimsAt(t0, "0123456789abcdef-"+mode.String()))))
			if !ran || !has || err != nil || c.AccountID != 7 || c.ModeratorID != 3 {
				t.Fatalf("ran=%v claims=%+v has=%v err=%v", ran, c, has, err)
			}
			if buf.Len() != 0 {
				t.Fatalf("valid call logged: %s", buf)
			}
		})
	}

	bad := map[string]string{"missing": "", "expired": expired, "bad signature": forged}
	for reason, tok := range bad {
		t.Run("warn lets "+reason+" through and logs it", func(t *testing.T) {
			g, buf := guardAt(t, ModeWarn, at)
			ran, _, has, err := call(g, incoming(tok))
			if !ran || has || err != nil {
				t.Fatalf("ran=%v claims=%v err=%v", ran, has, err)
			}
			log := buf.String()
			for _, want := range []string{reason, testMethod, "203.0.113.9:4242", "mode=warn"} {
				if !strings.Contains(log, want) {
					t.Errorf("log %q lacks %q", log, want)
				}
			}
			if tok != "" && strings.Contains(log, tok) {
				t.Error("the token itself was logged")
			}
		})
		t.Run("enforce refuses "+reason, func(t *testing.T) {
			g, buf := guardAt(t, ModeEnforce, at)
			ran, _, _, err := call(g, incoming(tok))
			if ran || status.Code(err) != codes.Unauthenticated {
				t.Fatalf("ran=%v err=%v; want Unauthenticated without running the handler", ran, err)
			}
			if !strings.Contains(buf.String(), reason) {
				t.Errorf("log %q lacks %q", buf, reason)
			}
		})
	}

	t.Run("enforce refuses a replayed jti", func(t *testing.T) {
		g, _ := guardAt(t, ModeEnforce, at)
		tok := sign(claimsAt(t0, "0123456789abcdef-twice"))
		if _, _, _, err := call(g, incoming(tok)); err != nil {
			t.Fatalf("first call: %v", err)
		}
		if ran, _, _, err := call(g, incoming(tok)); ran || status.Code(err) != codes.Unauthenticated {
			t.Fatalf("replay: ran=%v err=%v", ran, err)
		}
	})
}

func TestBearerParsing(t *testing.T) {
	for in, want := range map[string]string{
		"Bearer abc.def": "abc.def",
		"bearer abc.def": "abc.def",
		"Basic abc":      "",
		"Bearer":         "",
	} {
		ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", in))
		if got := bearer(ctx); got != want {
			t.Errorf("bearer(%q) = %q; want %q", in, got, want)
		}
	}
}

type fakeStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (f *fakeStream) Context() context.Context { return f.ctx }

func TestStream(t *testing.T) {
	at := t0.Add(time.Second)
	info := &grpc.StreamServerInfo{FullMethod: testMethod}

	g, _ := guardAt(t, ModeEnforce, at)
	var got Claims
	err := g.Stream(nil, &fakeStream{ctx: incoming(sign(claimsAt(t0, "0123456789abcdef-stream")))}, info,
		func(_ any, ss grpc.ServerStream) error { got, _ = ClaimsFrom(ss.Context()); return nil })
	if err != nil || got.AccountID != 7 {
		t.Fatalf("Stream(valid) = %v, claims %+v", err, got)
	}

	ran := false
	err = g.Stream(nil, &fakeStream{ctx: incoming("")}, info, func(any, grpc.ServerStream) error { ran = true; return nil })
	if ran || status.Code(err) != codes.Unauthenticated {
		t.Fatalf("Stream(missing) ran=%v err=%v", ran, err)
	}
}

func TestContextHelpers(t *testing.T) {
	ctx := context.Background()
	if _, ok := AccountID(ctx); ok {
		t.Fatal("AccountID on a bare context")
	}
	ctx = WithClaims(ctx, Claims{AccountID: 11})
	if id, ok := AccountID(ctx); !ok || id != 11 {
		t.Fatalf("AccountID = %d, %v", id, ok)
	}
	if _, ok := ModeratorID(ctx); ok {
		t.Fatal("ModeratorID without the claim")
	}
	ctx = WithClaims(ctx, Claims{ModeratorID: 5})
	if id, ok := ModeratorID(ctx); !ok || id != 5 {
		t.Fatalf("ModeratorID = %d, %v", id, ok)
	}
}
