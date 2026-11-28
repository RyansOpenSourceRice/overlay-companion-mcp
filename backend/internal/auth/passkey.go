package auth

import (
	"encoding/base64"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// Passkeys (WebAuthn) via go-webauthn. Ceremonies are two-step: Begin returns
// the options + session data the client must echo back to Finish. Challenge
// session data is client-held (signed by the library's challenge), so the
// server stays stateless here; credentials persist in auth_passkey.

// webAuthnUser adapts a User plus stored credentials to the library interface.
type webAuthnUser struct {
	user  *User
	creds []webauthn.Credential
}

func (u *webAuthnUser) WebAuthnID() []byte          { return []byte(u.user.ID) }
func (u *webAuthnUser) WebAuthnName() string        { return u.user.Username }
func (u *webAuthnUser) WebAuthnDisplayName() string { return u.user.Username }
func (u *webAuthnUser) WebAuthnCredentials() []webauthn.Credential {
	return u.creds
}

var (
	waOnce sync.Once
	wa     *webauthn.WebAuthn
	waErr  error
)

// webAuthn builds (once) the RP instance from service config. RPID defaults
// to localhost, matching the better-auth.ts fallback.
func (s *Service) webAuthn() (*webauthn.WebAuthn, error) {
	waOnce.Do(func() {
		rpID := s.cfg.RPID
		if rpID == "" {
			rpID = "localhost"
		}
		origins := s.cfg.RPOrigins
		if len(origins) == 0 {
			origins = []string{"http://localhost:8080"}
		}
		wa, waErr = webauthn.New(&webauthn.Config{
			RPDisplayName: "Overlay Companion",
			RPID:          rpID,
			RPOrigins:     origins,
		})
	})
	return wa, waErr
}

// toLibrary converts a stored credential to the library shape.
func toLibrary(c PasskeyCredential) webauthn.Credential {
	transports := make([]protocol.AuthenticatorTransport, 0, len(c.Transports))
	for _, t := range c.Transports {
		transports = append(transports, protocol.AuthenticatorTransport(t))
	}
	return webauthn.Credential{
		ID:              []byte(c.ID),
		PublicKey:       c.PublicKey,
		AttestationType: "none",
		Transport:       transports,
		Authenticator:   webauthn.Authenticator{SignCount: c.SignCount},
	}
}

// BeginPasskeyRegistration starts enrolling a passkey for an authenticated user.
func (s *Service) BeginPasskeyRegistration(userID string) (*protocol.CredentialCreation, *webauthn.SessionData, error) {
	w, err := s.webAuthn()
	if err != nil {
		return nil, nil, err
	}
	u, err := s.store.FindUserByID(userID)
	if err != nil || u == nil {
		return nil, nil, errors.New("unknown user")
	}
	stored, err := s.store.ListPasskeys(userID)
	if err != nil {
		return nil, nil, err
	}
	creds := make([]webauthn.Credential, 0, len(stored))
	for _, c := range stored {
		creds = append(creds, toLibrary(c))
	}
	// Exclude existing credentials so the authenticator creates a new one.
	exclude := make([]protocol.CredentialDescriptor, 0, len(creds))
	for _, c := range creds {
		exclude = append(exclude, c.Descriptor())
	}
	return w.BeginRegistration(&webAuthnUser{user: u, creds: creds},
		webauthn.WithExclusions(exclude))
}

// FinishPasskeyRegistration validates the ceremony and stores the credential.
func (s *Service) FinishPasskeyRegistration(userID string, session webauthn.SessionData, r *http.Request) error {
	w, err := s.webAuthn()
	if err != nil {
		return err
	}
	u, err := s.store.FindUserByID(userID)
	if err != nil || u == nil {
		return errors.New("unknown user")
	}
	stored, err := s.store.ListPasskeys(userID)
	if err != nil {
		return err
	}
	creds := make([]webauthn.Credential, 0, len(stored))
	for _, c := range stored {
		creds = append(creds, toLibrary(c))
	}
	cred, err := w.FinishRegistration(&webAuthnUser{user: u, creds: creds}, session, r)
	if err != nil {
		return err
	}
	transports := make([]string, 0, len(cred.Transport))
	for _, t := range cred.Transport {
		transports = append(transports, string(t))
	}
	now := time.Now().UTC()
	return s.store.SavePasskey(userID, PasskeyCredential{
		ID:             base64.RawURLEncoding.EncodeToString(cred.ID),
		PublicKey:      cred.PublicKey,
		AttestationFmt: cred.AttestationFormat,
		SignCount:      cred.Authenticator.SignCount,
		Transports:     transports,
		CreatedAt:      now,
	})
}

// BeginPasskeyLogin starts an assertion ceremony for a user with passkeys.
func (s *Service) BeginPasskeyLogin(userID string) (*protocol.CredentialAssertion, *webauthn.SessionData, error) {
	w, err := s.webAuthn()
	if err != nil {
		return nil, nil, err
	}
	u, err := s.store.FindUserByID(userID)
	if err != nil || u == nil {
		return nil, nil, errors.New("unknown user")
	}
	stored, err := s.store.ListPasskeys(userID)
	if err != nil {
		return nil, nil, err
	}
	if len(stored) == 0 {
		return nil, nil, errors.New("no passkeys enrolled")
	}
	creds := make([]webauthn.Credential, 0, len(stored))
	for _, c := range stored {
		creds = append(creds, toLibrary(c))
	}
	return w.BeginLogin(&webAuthnUser{user: u, creds: creds})
}

// FinishPasskeyLogin validates the assertion, opens a session, and updates
// the credential sign count (clone detection lives in the library).
func (s *Service) FinishPasskeyLogin(userID string, session webauthn.SessionData, r *http.Request, ip string) (*SessionWithToken, error) {
	return s.finishPasskeyLogin(userID, session, r, ip)
}

// BeginPasskeyLoginByEmail starts an assertion ceremony identified by email
// (the login entry point is unauthenticated).
func (s *Service) BeginPasskeyLoginByEmail(email string) (*protocol.CredentialAssertion, *webauthn.SessionData, error) {
	u, _, err := s.store.FindUserByEmail(email)
	if err != nil || u == nil {
		return nil, nil, errors.New("unknown user")
	}
	return s.BeginPasskeyLogin(u.ID)
}

// FinishPasskeyLoginByEmail completes an email-identified ceremony.
func (s *Service) FinishPasskeyLoginByEmail(email string, session webauthn.SessionData, r *http.Request, ip string) (*SessionWithToken, error) {
	u, _, err := s.store.FindUserByEmail(email)
	if err != nil || u == nil {
		return nil, errors.New("unknown user")
	}
	return s.finishPasskeyLogin(u.ID, session, r, ip)
}

func (s *Service) finishPasskeyLogin(userID string, session webauthn.SessionData, r *http.Request, ip string) (*SessionWithToken, error) {
	w, err := s.webAuthn()
	if err != nil {
		return nil, err
	}
	u, err := s.store.FindUserByID(userID)
	if err != nil || u == nil {
		return nil, errors.New("unknown user")
	}
	stored, err := s.store.ListPasskeys(userID)
	if err != nil {
		return nil, err
	}
	creds := make([]webauthn.Credential, 0, len(stored))
	for _, c := range stored {
		creds = append(creds, toLibrary(c))
	}
	cred, err := w.FinishLogin(&webAuthnUser{user: u, creds: creds}, session, r)
	if err != nil {
		return nil, err
	}
	credID := base64.RawURLEncoding.EncodeToString(cred.ID)
	_ = s.store.UpdatePasskeySignCount(credID, cred.Authenticator.SignCount)
	return s.openSession(u, ip)
}
