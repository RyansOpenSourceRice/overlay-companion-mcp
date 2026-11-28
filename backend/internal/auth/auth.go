// Package auth is the embedded Go authentication service: the
// BetterAuth-equivalent for the Go backend. No external identity provider is
// required; OIDC is an opt-in path to the operator's IdP (Authentik, Zitadel,
// Keycloak, …).
//
// Feature parity with the TS Better Auth layer (§7): email/password
// (Argon2id, ≥12 chars), TOTP 2FA + backup codes, passkeys/WebAuthn,
// social/OIDC login, roles (admin via ADMIN_EMAIL), and DB-backed sessions
// storing token hashes only with a per-session CSRF token.
//
// Tables live in schema.sql (auth_*), applied by ApplyAuthSchema on the same
// database file the app store uses. Persistence goes through the Store
// interface below — no driver types leak into handlers.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

//go:embed schema.sql
var schemaSQL string

// Schema returns the idempotent auth DDL.
func Schema() string { return SchemaSQL() }

// SchemaSQL exposes the embedded schema for the sqlite driver.
func SchemaSQL() string { return schemaSQL }

// Argon2id parameters (OWASP recommended).
const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 4
	argonKeyLen  = 32
	argonSaltLen = 16
)

// Config tunes the service; zero values are safe defaults for local use.
type Config struct {
	// AdminEmail grants the admin role (matches ADMIN_EMAIL semantics).
	AdminEmail string
	// SessionTTL bounds session lifetime (default 30 days).
	SessionTTL time.Duration
	// RPID / RPOrigins configure WebAuthn (default localhost).
	RPID      string
	RPOrigins []string
	// OIDCIssuer enables social login; empty disables the OIDC path.
	OIDCIssuer   string
	OIDCClientID string
}

// User is the identity row.
type User struct {
	ID          string
	Email       string
	Username    string
	Role        string
	TOTPEnabled bool
	CreatedAt   time.Time
}

// Session is a validated session (token hashes stay in the store).
type Session struct {
	ID        string
	User      *User
	CSRFToken string
	ExpiresAt time.Time
}

// Service implements registration, login, sessions, TOTP, and OAuth linking.
type Service struct {
	store Store
	cfg   Config
}

// NewService returns a Service over store with cfg defaults applied.
func NewService(store Store, cfg Config) *Service {
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = 30 * 24 * time.Hour
	}
	cfg.AdminEmail = strings.ToLower(strings.TrimSpace(cfg.AdminEmail))
	return &Service{store: store, cfg: cfg}
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewToken mints a 256-bit session token (hex).
func NewToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// HashPassword hashes with Argon2id (PHC-ish encoding: $argon2id$v=19$m=..,t=..,p=..$salt$hash).
func HashPassword(password string) (string, error) {
	if len(password) < 12 {
		return "", errors.New("password must be at least 12 characters")
	}
	var salt [argonSaltLen]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return "", err
	}
	hash := argon2.IDKey([]byte(password), salt[:], argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemory, argonTime, argonThreads,
		hex.EncodeToString(salt[:]), hex.EncodeToString(hash)), nil
}

// VerifyPassword compares a password against a stored hash (constant-time).
func VerifyPassword(stored, password string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var mem, t uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &t, &threads); err != nil {
		return false
	}
	salt, err1 := hex.DecodeString(parts[4])
	want, err2 := hex.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, t, mem, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// roleFor grants admin to the configured admin email.
func (s *Service) roleFor(email string) string {
	if s.cfg.AdminEmail != "" && strings.EqualFold(email, s.cfg.AdminEmail) {
		return "admin"
	}
	return "user"
}

// Register creates a local user and opens a session (sign-ups are gated by
// the caller, matching the admin-opt-in posture).
func (s *Service) Register(email, username, password, ip string) (*SessionWithToken, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	username = strings.TrimSpace(username)
	if email == "" || username == "" {
		return nil, errors.New("email and username are required")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	u := &User{ID: newID(), Email: email, Username: username, Role: s.roleFor(email), CreatedAt: time.Now().UTC()}
	if err := s.store.CreateUser(u, hash); err != nil {
		return nil, err
	}
	return s.openSession(u, ip)
}

// Login verifies credentials and opens a session.
func (s *Service) Login(email, password, ip string) (*SessionWithToken, error) {
	u, hash, err := s.store.FindUserByEmail(strings.ToLower(strings.TrimSpace(email)))
	if err != nil || u == nil || hash == "" {
		return nil, errors.New("invalid credentials")
	}
	if !VerifyPassword(hash, password) {
		return nil, errors.New("invalid credentials")
	}
	return s.openSession(u, ip)
}

// openSession mints a token, stores its hash, and returns the session.
// Callers set the signed session cookie; only the hash is persisted. The raw
// token is exposed exactly once, at creation.
func (s *Service) openSession(u *User, ip string) (*SessionWithToken, error) {
	token, err := NewToken()
	if err != nil {
		return nil, err
	}
	csrf, err := NewToken()
	if err != nil {
		return nil, err
	}
	sess := &Session{ID: newID(), User: u, CSRFToken: csrf, ExpiresAt: time.Now().UTC().Add(s.cfg.SessionTTL)}
	if err := s.store.CreateSession(sess, tokenHash(token), ip); err != nil {
		return nil, err
	}
	return &SessionWithToken{Session: sess, Token: token}, nil
}

// SessionWithToken carries the raw token once, at creation.
type SessionWithToken struct {
	*Session
	Token string
}

// Authenticate resolves a raw session token to its session (expiry-enforced).
func (s *Service) Authenticate(token string) (*Session, error) {
	sess, err := s.store.FindSessionByHash(tokenHash(token))
	if err != nil || sess == nil {
		return nil, errors.New("invalid session")
	}
	if time.Now().UTC().After(sess.ExpiresAt) {
		_ = s.store.DeleteSession(sess.ID)
		return nil, errors.New("session expired")
	}
	return sess, nil
}

// Logout revokes one session.
func (s *Service) Logout(sessionID string) error { return s.store.DeleteSession(sessionID) }

// LogoutAll revokes every session for a user (delete-account / reset flows).
func (s *Service) LogoutAll(userID string) error { return s.store.DeleteUserSessions(userID) }

// DeleteAccount removes the user and cascades sessions/credentials.
func (s *Service) DeleteAccount(userID string) error { return s.store.DeleteUser(userID) }
