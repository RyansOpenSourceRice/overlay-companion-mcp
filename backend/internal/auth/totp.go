package auth

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image/png"

	"github.com/pquerna/otp/totp"
)

// TOTP enrollment and verification (second factor alongside password).

// BeginTOTP creates a new secret and returns it plus a QR PNG for the
// authenticator app. The secret is stored unconfirmed until ConfirmTOTP.
func (s *Service) BeginTOTP(userID, accountName, issuer string) (secret string, qrPNG []byte, err error) {
	key, err := totp.Generate(totp.GenerateOpts{Issuer: issuer, AccountName: accountName})
	if err != nil {
		return "", nil, err
	}
	if err := s.store.SetTOTPSecret(userID, key.Secret(), false); err != nil {
		return "", nil, err
	}
	img, err := key.Image(256, 256)
	if err != nil {
		return "", nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", nil, err
	}
	return key.Secret(), buf.Bytes(), nil
}

// ConfirmTOTP verifies the first code and marks the secret confirmed.
func (s *Service) ConfirmTOTP(userID, code string) error {
	secret, _, err := s.store.GetTOTPSecret(userID)
	if err != nil || secret == "" {
		return errors.New("no pending TOTP enrollment")
	}
	if !totp.Validate(code, secret) {
		return errors.New("invalid code")
	}
	u, err := s.store.FindUserByID(userID)
	if err != nil || u == nil {
		return errors.New("unknown user")
	}
	u.TOTPEnabled = true
	if err := s.store.UpdateUser(u); err != nil {
		return err
	}
	return s.store.SetTOTPConfirmed(userID)
}

// VerifyTOTP checks a login-time code (or a single-use backup code).
func (s *Service) VerifyTOTP(userID, code string) error {
	secret, confirmed, err := s.store.GetTOTPSecret(userID)
	if err != nil || !confirmed || secret == "" {
		return errors.New("TOTP not enrolled")
	}
	if totp.Validate(code, secret) {
		return nil
	}
	sum := sha256.Sum256([]byte(code))
	used, err := s.store.UseBackupCode(userID, hex.EncodeToString(sum[:]))
	if err != nil || !used {
		return errors.New("invalid code")
	}
	return nil
}

// DisableTOTP removes the second factor.
func (s *Service) DisableTOTP(userID string) error {
	u, err := s.store.FindUserByID(userID)
	if err != nil || u == nil {
		return errors.New("unknown user")
	}
	u.TOTPEnabled = false
	if err := s.store.UpdateUser(u); err != nil {
		return err
	}
	return s.store.SetTOTPSecret(userID, "", false)
}

// IssueBackupCodes generates n single-use codes, storing hashes only.
func (s *Service) IssueBackupCodes(userID string, n int) ([]string, error) {
	if n <= 0 || n > 20 {
		n = 10
	}
	codes := make([]string, 0, n)
	hashes := make([]string, 0, n)
	for range n {
		c, err := NewToken()
		if err != nil {
			return nil, err
		}
		code := c[:12]
		sum := sha256.Sum256([]byte(code))
		codes = append(codes, code)
		hashes = append(hashes, hex.EncodeToString(sum[:]))
	}
	if err := s.store.AddBackupCodes(userID, hashes); err != nil {
		return nil, err
	}
	return codes, nil
}
