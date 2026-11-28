-- Overlay Companion MCP — Go auth tables (BetterAuth-equivalent, embedded).
--
-- Owned by internal/auth, applied via ApplyAuthSchema. Idempotent
-- (CREATE ... IF NOT EXISTS), safe to re-run. Separate from Better Auth's
-- Kysely-owned tables so the Go backend and the TS server run side-by-side
-- during the migration; the cutover migrates rows, not live traffic.
--
-- Token hashes only: session tokens, backup codes, and OAuth tokens are
-- stored as SHA-256 hex, never raw.

CREATE TABLE IF NOT EXISTS auth_user (
  id            TEXT PRIMARY KEY,
  email         TEXT NOT NULL UNIQUE,
  username      TEXT NOT NULL UNIQUE,
  password_hash TEXT,                 -- Argon2id PHC string; NULL for OAuth-only users
  role          TEXT NOT NULL DEFAULT 'user',  -- 'admin' | 'user'
  totp_enabled  INTEGER NOT NULL DEFAULT 0,
  created_at    TEXT,
  updated_at    TEXT
);
CREATE INDEX IF NOT EXISTS idx_auth_user_email ON auth_user (email);

CREATE TABLE IF NOT EXISTS auth_session (
  id          TEXT PRIMARY KEY,
  user_id     TEXT NOT NULL REFERENCES auth_user(id) ON DELETE CASCADE,
  token_hash  TEXT NOT NULL UNIQUE,   -- SHA-256 hex of the session token
  csrf_token  TEXT NOT NULL,
  expires_at  TEXT NOT NULL,
  ip_address  TEXT,
  created_at  TEXT
);
CREATE INDEX IF NOT EXISTS idx_auth_session_token ON auth_session (token_hash);
CREATE INDEX IF NOT EXISTS idx_auth_session_user ON auth_session (user_id);

CREATE TABLE IF NOT EXISTS auth_totp (
  user_id    TEXT PRIMARY KEY REFERENCES auth_user(id) ON DELETE CASCADE,
  secret_enc TEXT NOT NULL,           -- base32 secret (encrypt at rest per deployment)
  confirmed  INTEGER NOT NULL DEFAULT 0,
  created_at TEXT
);

CREATE TABLE IF NOT EXISTS auth_backup_code (
  id         TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES auth_user(id) ON DELETE CASCADE,
  code_hash  TEXT NOT NULL,           -- SHA-256 hex
  used       INTEGER NOT NULL DEFAULT 0,
  created_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_auth_backup_user ON auth_backup_code (user_id);

CREATE TABLE IF NOT EXISTS auth_passkey (
  id              TEXT PRIMARY KEY,   -- base64url credential id
  user_id         TEXT NOT NULL REFERENCES auth_user(id) ON DELETE CASCADE,
  public_key      BLOB NOT NULL,      -- COSE public key bytes
  attestation_fmt TEXT,
  sign_count      INTEGER NOT NULL DEFAULT 0,
  transports      TEXT,               -- JSON array
  backed_up       INTEGER NOT NULL DEFAULT 0,
  created_at      TEXT,
  last_used_at    TEXT
);
CREATE INDEX IF NOT EXISTS idx_auth_passkey_user ON auth_passkey (user_id);

CREATE TABLE IF NOT EXISTS auth_oauth_account (
  id             TEXT PRIMARY KEY,
  user_id        TEXT NOT NULL REFERENCES auth_user(id) ON DELETE CASCADE,
  provider       TEXT NOT NULL,        -- issuer host, e.g. 'auth.example.com'
  provider_user  TEXT NOT NULL,        -- `sub` at the provider
  created_at     TEXT,
  UNIQUE(provider, provider_user)
);
CREATE INDEX IF NOT EXISTS idx_auth_oauth_user ON auth_oauth_account (user_id);
