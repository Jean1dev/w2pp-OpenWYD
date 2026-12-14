// Package account holds the web platform's account logic: sign-up and the
// credential check the BFF uses to mint a session cookie. It writes only the
// `account` row (cold storage) — never live character state — so it is safe to
// run outside tmServer's single-owner game loop (web-platform-plan.md).
package account

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jeanluca/w2pp-openwyd/internal/domain"
	"github.com/jeanluca/w2pp-openwyd/internal/playcode"
	"github.com/jeanluca/w2pp-openwyd/internal/secret"
	"github.com/jeanluca/w2pp-openwyd/internal/store"
)

// Store is the persistence surface the service needs (satisfied by *store.Store).
// Kept as an interface so the service is unit-testable without a live database.
type Store interface {
	AccountByName(ctx context.Context, name string) (store.AccountAuth, error)
	AccountAuthByID(ctx context.Context, id int64) (store.AccountAuth, error)
	UpdatePassHash(ctx context.Context, id int64, passHash string) error
	SaveAccount(ctx context.Context, acc domain.Account) (int64, error)
	IssuePlayCode(ctx context.Context, accountID int64, codeHash []byte, expiresAt time.Time) (store.PlayCodeIssue, error)
}

// Service creates and authenticates web accounts.
type Service struct {
	store Store
	now   func() time.Time
}

// New builds the account service over the given store.
func New(s Store) *Service { return &Service{store: s, now: time.Now} }

// CreateResult is the business outcome of a sign-up attempt.
type CreateResult int

const (
	// CreateOK means the account was created; the returned id is valid.
	CreateOK CreateResult = iota
	// CreateNameTaken means the canonical name already exists.
	CreateNameTaken
	// CreateInvalid means name/password/email failed validation.
	CreateInvalid
)

// Account-name rules: 4–12 ASCII alphanumerics (the legacy login field is short
// and case-insensitive). Passwords are at least 4 chars. These are intentionally
// conservative; tighten as product needs dictate.
const (
	minNameLen = 4
	maxNameLen = 12
	minPassLen = 4
)

// Create registers a new account. The name is canonicalized to lowercase; the
// password is stored only as an argon2id hash (never plaintext). Email is
// optional but, when present, must parse as an address.
//
// Business outcomes (invalid input, name taken) are returned as a CreateResult,
// not an error — error is reserved for infrastructure failures. A concurrent
// sign-up that wins the unique-name race is reported as CreateNameTaken via the
// Postgres unique violation, so the DB constraint is the final arbiter.
func (s *Service) Create(ctx context.Context, name, password, email string) (CreateResult, int64, error) {
	canonical := strings.ToLower(strings.TrimSpace(name))
	if !validName(canonical) || len(password) < minPassLen || !validEmail(email) {
		return CreateInvalid, 0, nil
	}

	switch _, err := s.store.AccountByName(ctx, canonical); {
	case err == nil:
		return CreateNameTaken, 0, nil
	case !errors.Is(err, store.ErrNotFound):
		return CreateInvalid, 0, fmt.Errorf("account: lookup %q: %w", canonical, err)
	}

	passHash, err := secret.HashSecret(password)
	if err != nil {
		return CreateInvalid, 0, fmt.Errorf("account: hash password: %w", err)
	}

	id, err := s.store.SaveAccount(ctx, domain.Account{
		Name:     canonical,
		PassHash: passHash,
		Email:    email,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return CreateNameTaken, 0, nil
		}
		return CreateInvalid, 0, fmt.Errorf("account: save %q: %w", canonical, err)
	}
	return CreateOK, id, nil
}

// Verify reports whether name+password match a stored account. A missing account
// or wrong password both return ok=false (no account enumeration via timing is
// attempted here beyond the constant-time hash compare). blocked reflects
// account.is_blocked; role is account.role ('player'/'moderator'/'admin') so the
// BFF can gate the moderator UI — authorization itself stays server-side in the
// NpcAdminService, this is only a UI hint.
func (s *Service) Verify(ctx context.Context, name, password string) (ok bool, accountID int64, blocked bool, role string, err error) {
	canonical := strings.ToLower(strings.TrimSpace(name))
	auth, err := s.store.AccountByName(ctx, canonical)
	if errors.Is(err, store.ErrNotFound) {
		return false, 0, false, "", nil
	}
	if err != nil {
		return false, 0, false, "", fmt.Errorf("account: lookup %q: %w", canonical, err)
	}
	match, err := secret.VerifySecret(password, auth.PassHash)
	if err != nil {
		return false, 0, false, "", fmt.Errorf("account: verify password: %w", err)
	}
	if !match {
		return false, 0, false, "", nil
	}
	return true, auth.ID, auth.IsBlocked, auth.Role, nil
}

// ChangePasswordResult is the business outcome of ChangePassword.
type ChangePasswordResult int

const (
	// ChangePasswordOK means the new hash was stored.
	ChangePasswordOK ChangePasswordResult = iota
	// ChangePasswordWrongPassword means the current password did not match.
	ChangePasswordWrongPassword
	// ChangePasswordInvalid means the new password is too short or unchanged.
	ChangePasswordInvalid
	// ChangePasswordNoAccount means no account has that id.
	ChangePasswordNoAccount
	// ChangePasswordBlocked means the account is blocked; nothing was changed.
	ChangePasswordBlocked
)

// ChangePassword replaces the account's password after re-verifying the current
// one, so a hijacked session cookie alone cannot take over the account. Only the
// argon2id hash is stored (never plaintext). The same hash is used by the game
// login, so the new password applies in-game too. Business refusals are results,
// not errors — error is reserved for infrastructure failures.
func (s *Service) ChangePassword(ctx context.Context, accountID int64, current, next string) (ChangePasswordResult, error) {
	auth, err := s.store.AccountAuthByID(ctx, accountID)
	if errors.Is(err, store.ErrNotFound) {
		return ChangePasswordNoAccount, nil
	}
	if err != nil {
		return ChangePasswordNoAccount, fmt.Errorf("account: lookup id %d: %w", accountID, err)
	}
	if auth.IsBlocked {
		return ChangePasswordBlocked, nil
	}
	match, err := secret.VerifySecret(current, auth.PassHash)
	if err != nil {
		return ChangePasswordNoAccount, fmt.Errorf("account: verify password: %w", err)
	}
	if !match {
		return ChangePasswordWrongPassword, nil
	}
	if len(next) < minPassLen || next == current {
		return ChangePasswordInvalid, nil
	}
	passHash, err := secret.HashSecret(next)
	if err != nil {
		return ChangePasswordNoAccount, fmt.Errorf("account: hash password: %w", err)
	}
	if err := s.store.UpdatePassHash(ctx, accountID, passHash); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ChangePasswordNoAccount, nil
		}
		return ChangePasswordNoAccount, fmt.Errorf("account: update password %d: %w", accountID, err)
	}
	return ChangePasswordOK, nil
}

// PlayCodeResult is the business outcome of IssuePlayCode.
type PlayCodeResult int

const (
	// PlayCodeOK means a code was stored; name and code are set.
	PlayCodeOK PlayCodeResult = iota
	// PlayCodeNoAccount means no account has that id.
	PlayCodeNoAccount
	// PlayCodeBlocked means the account is blocked; no code was stored.
	PlayCodeBlocked
)

// IssuePlayCode stores a fresh one-time login code for accountID and returns
// it with the account's login name (web client ADR 017). The caller must have
// authenticated the request; the code itself is never logged.
func (s *Service) IssuePlayCode(ctx context.Context, accountID int64) (res PlayCodeResult, name, code string, err error) {
	code, err = playcode.New()
	if err != nil {
		return PlayCodeNoAccount, "", "", fmt.Errorf("account: new play code: %w", err)
	}
	issued, err := s.store.IssuePlayCode(ctx, accountID, playcode.Hash(code), s.now().Add(playcode.TTL))
	if errors.Is(err, store.ErrNotFound) {
		return PlayCodeNoAccount, "", "", nil
	}
	if err != nil {
		return PlayCodeNoAccount, "", "", fmt.Errorf("account: issue play code: %w", err)
	}
	if issued.Blocked {
		return PlayCodeBlocked, "", "", nil
	}
	return PlayCodeOK, issued.Name, code, nil
}

// validName enforces the 4–12 ASCII-alphanumeric login rule on an already
// lowercased name.
func validName(name string) bool {
	if len(name) < minNameLen || len(name) > maxNameLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// validEmail accepts an empty address (email is optional) or any RFC 5322
// address that net/mail can parse.
func validEmail(email string) bool {
	if email == "" {
		return true
	}
	_, err := mail.ParseAddress(email)
	return err == nil
}

// isUniqueViolation reports whether err is a Postgres unique-constraint
// violation (SQLSTATE 23505), used to turn a lost name race into CreateNameTaken.
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
