package auth

import "time"

// Store is the auth persistence contract: users, sessions (hash-only),
// TOTP, backup codes, passkeys, and OAuth links. Implemented by
// internal/store/sqlite on the same database file as the app store.
type Store interface {
	CreateUser(u *User, passwordHash string) error
	FindUserByEmail(email string) (*User, string, error)
	FindUserByID(id string) (*User, error)
	UpdateUser(u *User) error
	DeleteUser(id string) error

	CreateSession(s *Session, tokenHash, ip string) error
	FindSessionByHash(tokenHash string) (*Session, error)
	DeleteSession(id string) error
	DeleteUserSessions(userID string) error

	SetTOTPSecret(userID, secret string, confirmed bool) error
	GetTOTPSecret(userID string) (secret string, confirmed bool, err error)
	SetTOTPConfirmed(userID string) error

	AddBackupCodes(userID string, codeHashes []string) error
	UseBackupCode(userID, codeHash string) (bool, error)

	SavePasskey(userID string, cred PasskeyCredential) error
	ListPasskeys(userID string) ([]PasskeyCredential, error)
	UpdatePasskeySignCount(credentialID string, signCount uint32) error

	LinkOAuthAccount(userID, provider, providerUser string) error
	FindUserByOAuth(provider, providerUser string) (*User, error)
}

// PasskeyCredential is the stored WebAuthn credential (driver-agnostic so
// handlers never import the WebAuthn library).
type PasskeyCredential struct {
	ID             string
	PublicKey      []byte
	AttestationFmt string
	SignCount      uint32
	Transports     []string
	BackedUp       bool
	CreatedAt      time.Time
	LastUsedAt     *time.Time
}
