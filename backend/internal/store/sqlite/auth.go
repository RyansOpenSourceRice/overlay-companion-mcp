package sqlite

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/auth"
)

func newUUID() string { return uuid.NewString() }

// Auth persistence for auth.Store on the same database file. Password and
// token hashes only — raw secrets never touch disk.

// ApplyAuthSchema creates the auth_* tables (idempotent).
func (d *DB) ApplyAuthSchema() error {
	if _, err := d.sql.Exec(auth.Schema()); err != nil {
		return err
	}
	return nil
}

func scanAuthUser(row *sql.Row, u *auth.User) (string, error) {
	var totp int
	var created sql.NullString
	var hash sql.NullString
	err := row.Scan(&u.ID, &u.Email, &u.Username, &hash, &u.Role, &totp, &created, new(sql.NullString))
	if err != nil {
		return "", err
	}
	u.TOTPEnabled = totp != 0
	if t, err := time.Parse(time.RFC3339, created.String); err == nil {
		u.CreatedAt = t
	}
	return hash.String, nil
}

// CreateUser inserts an identity row.
func (d *DB) CreateUser(u *auth.User, passwordHash string) error {
	_, err := d.sql.Exec(`INSERT INTO auth_user(id,email,username,password_hash,role,totp_enabled,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`,
		u.ID, u.Email, u.Username, nullIfEmpty(passwordHash), u.Role, 0, now(), now())
	return err
}

// FindUserByEmail returns the user plus stored password hash ("" for OAuth-only).
func (d *DB) FindUserByEmail(email string) (*auth.User, string, error) {
	u := &auth.User{}
	hash, err := scanAuthUser(d.sql.QueryRow(`SELECT id,email,username,password_hash,role,totp_enabled,created_at,updated_at FROM auth_user WHERE email=?`, email), u)
	if err == sql.ErrNoRows {
		return nil, "", nil
	}
	return u, hash, err
}

// FindUserByID fetches an identity by id.
func (d *DB) FindUserByID(id string) (*auth.User, error) {
	u := &auth.User{}
	_, err := scanAuthUser(d.sql.QueryRow(`SELECT id,email,username,password_hash,role,totp_enabled,created_at,updated_at FROM auth_user WHERE id=?`, id), u)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

// UpdateUser persists role/username/email/totp flag changes.
func (d *DB) UpdateUser(u *auth.User) error {
	totp := 0
	if u.TOTPEnabled {
		totp = 1
	}
	_, err := d.sql.Exec(`UPDATE auth_user SET email=?,username=?,role=?,totp_enabled=?,updated_at=? WHERE id=?`,
		u.Email, u.Username, u.Role, totp, now(), u.ID)
	return err
}

// DeleteUser removes the identity (sessions/credentials cascade).
func (d *DB) DeleteUser(id string) error {
	_, err := d.sql.Exec(`DELETE FROM auth_user WHERE id=?`, id)
	return err
}

// CreateSession stores a session (token hash only).
func (d *DB) CreateSession(s *auth.Session, tokenHash, ip string) error {
	_, err := d.sql.Exec(`INSERT INTO auth_session(id,user_id,token_hash,csrf_token,expires_at,ip_address,created_at) VALUES(?,?,?,?,?,?,?)`,
		s.ID, s.User.ID, tokenHash, s.CSRFToken, s.ExpiresAt.UTC().Format(time.RFC3339), nullIfEmpty(ip), now())
	return err
}

// FindSessionByHash resolves a session and joins its user.
func (d *DB) FindSessionByHash(tokenHash string) (*auth.Session, error) {
	var sess auth.Session
	u := &auth.User{}
	var expires, created sql.NullString
	var csrf, ip sql.NullString
	err := d.sql.QueryRow(`SELECT s.id,s.csrf_token,s.expires_at,s.ip_address,s.created_at,
		u.id,u.email,u.username,u.role,u.totp_enabled,u.created_at
		FROM auth_session s JOIN auth_user u ON u.id=s.user_id WHERE s.token_hash=?`, tokenHash).
		Scan(&sess.ID, &csrf, &expires, &ip, &created, &u.ID, &u.Email, &u.Username, &u.Role, new(int), new(sql.NullString))
	// NOTE: totp flag + user created_at are not needed for session checks;
	// scan into throwaway to keep the join cheap.
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sess.User = u
	sess.CSRFToken = csrf.String
	if t, err := time.Parse(time.RFC3339, expires.String); err == nil {
		sess.ExpiresAt = t
	}
	return &sess, nil
}

// DeleteSession revokes one session.
func (d *DB) DeleteSession(id string) error {
	_, err := d.sql.Exec(`DELETE FROM auth_session WHERE id=?`, id)
	return err
}

// DeleteUserSessions revokes all of a user's sessions.
func (d *DB) DeleteUserSessions(userID string) error {
	_, err := d.sql.Exec(`DELETE FROM auth_session WHERE user_id=?`, userID)
	return err
}

// SetTOTPSecret stores (or clears) the TOTP secret.
func (d *DB) SetTOTPSecret(userID, secret string, confirmed bool) error {
	c := 0
	if confirmed {
		c = 1
	}
	_, err := d.sql.Exec(`INSERT INTO auth_totp(user_id,secret_enc,confirmed,created_at) VALUES(?,?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET secret_enc=excluded.secret_enc,confirmed=excluded.confirmed`,
		userID, secret, c, now())
	return err
}

// GetTOTPSecret fetches the TOTP secret and confirmation state.
func (d *DB) GetTOTPSecret(userID string) (string, bool, error) {
	var secret sql.NullString
	var confirmed int
	err := d.sql.QueryRow(`SELECT secret_enc,confirmed FROM auth_totp WHERE user_id=?`, userID).Scan(&secret, &confirmed)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return secret.String, confirmed != 0, err
}

// SetTOTPConfirmed marks the enrolled secret confirmed.
func (d *DB) SetTOTPConfirmed(userID string) error {
	_, err := d.sql.Exec(`UPDATE auth_totp SET confirmed=1 WHERE user_id=?`, userID)
	return err
}

// AddBackupCodes stores hashed single-use codes.
func (d *DB) AddBackupCodes(userID string, codeHashes []string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, h := range codeHashes {
		if _, err := tx.Exec(`INSERT INTO auth_backup_code(id,user_id,code_hash,used,created_at) VALUES(?,?,?,?,?)`,
			newUUID(), userID, h, 0, now()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UseBackupCode consumes one unused code hash.
func (d *DB) UseBackupCode(userID, codeHash string) (bool, error) {
	res, err := d.sql.Exec(`UPDATE auth_backup_code SET used=1 WHERE user_id=? AND code_hash=? AND used=0`, userID, codeHash)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// SavePasskey stores a WebAuthn credential.
func (d *DB) SavePasskey(userID string, cred auth.PasskeyCredential) error {
	transports, _ := json.Marshal(cred.Transports)
	_, err := d.sql.Exec(`INSERT INTO auth_passkey(id,user_id,public_key,attestation_fmt,sign_count,transports,backed_up,created_at,last_used_at)
		VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`,
		cred.ID, userID, cred.PublicKey, cred.AttestationFmt, int64(cred.SignCount), string(transports), boolInt(cred.BackedUp), now(), nil)
	return err
}

// ListPasskeys returns a user's credentials.
func (d *DB) ListPasskeys(userID string) ([]auth.PasskeyCredential, error) {
	rows, err := d.sql.Query(`SELECT id,public_key,attestation_fmt,sign_count,transports,backed_up,created_at,last_used_at FROM auth_passkey WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []auth.PasskeyCredential
	for rows.Next() {
		var c auth.PasskeyCredential
		var transports, created, last sql.NullString
		var backed int
		var sign int64
		if err := rows.Scan(&c.ID, &c.PublicKey, &c.AttestationFmt, &sign, &transports, &backed, &created, &last); err != nil {
			return nil, err
		}
		c.SignCount = uint32(sign)
		c.BackedUp = backed != 0
		_ = json.Unmarshal([]byte(transports.String), &c.Transports)
		if t, err := time.Parse(time.RFC3339, created.String); err == nil {
			c.CreatedAt = t
		}
		if last.Valid {
			if t, err := time.Parse(time.RFC3339, last.String); err == nil {
				c.LastUsedAt = &t
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// UpdatePasskeySignCount advances the clone-detection counter.
func (d *DB) UpdatePasskeySignCount(credentialID string, signCount uint32) error {
	_, err := d.sql.Exec(`UPDATE auth_passkey SET sign_count=?,last_used_at=? WHERE id=?`, int64(signCount), now(), credentialID)
	return err
}

// LinkOAuthAccount attaches a provider identity to a user.
func (d *DB) LinkOAuthAccount(userID, provider, providerUser string) error {
	_, err := d.sql.Exec(`INSERT INTO auth_oauth_account(id,user_id,provider,provider_user,created_at) VALUES(?,?,?,?,?)
		ON CONFLICT(provider,provider_user) DO NOTHING`, newUUID(), userID, provider, providerUser, now())
	return err
}

// FindUserByOAuth resolves a provider identity to its user.
func (d *DB) FindUserByOAuth(provider, providerUser string) (*auth.User, error) {
	u := &auth.User{}
	_, err := scanAuthUser(d.sql.QueryRow(`SELECT u.id,u.email,u.username,u.password_hash,u.role,u.totp_enabled,u.created_at,u.updated_at
		FROM auth_user u JOIN auth_oauth_account o ON o.user_id=u.id WHERE o.provider=? AND o.provider_user=?`, provider, providerUser), u)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return u, err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
