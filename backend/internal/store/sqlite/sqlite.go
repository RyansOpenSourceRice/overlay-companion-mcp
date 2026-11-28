// Package sqlite is the first Store driver: embedded SQLite (pure Go, no
// cgo) speaking the canonical schema in infra/libsql/schema/001_init.sql.
// The file layout is identical to the TypeScript LibSqlStore default
// (file:/data/companion.db), so the Go backend and the TS server can share
// one database file during the side-by-side migration. A future Turso-remote
// driver implements store.Store without touching callers.
package sqlite

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
	"time"

	_ "github.com/glebarez/go-sqlite"
	"github.com/google/uuid"

	"github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/store"
)

// DB is a store.Store backed by database/sql.
type DB struct {
	sql *sql.DB
}

// Open connects to a SQLite file. dsn is a filesystem path (":memory:" for
// tests); schemaSQL is the idempotent DDL applied on boot.
func Open(dsn, schemaSQL string) (*DB, error) {
	if dsn != "" && dsn != ":memory:" {
		if err := os.MkdirAll(dirOf(dsn), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	sqldb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	if _, err := sqldb.Exec("PRAGMA journal_mode=WAL"); err != nil {
		_ = sqldb.Close()
		return nil, fmt.Errorf("pragma wal: %w", err)
	}
	if schemaSQL != "" {
		if _, err := sqldb.Exec(schemaSQL); err != nil {
			_ = sqldb.Close()
			return nil, fmt.Errorf("apply schema: %w", err)
		}
	}
	return &DB{sql: sqldb}, nil
}

func dirOf(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return "."
}

// Close releases the database handle.
func (d *DB) Close() error { return d.sql.Close() }

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func scanConn(row interface {
	Scan(...any) error
}) (*store.Connection, error) {
	var c store.Connection
	var created, updated, last sql.NullString
	var ssl, active int
	var username, hash, desc sql.NullString
	if err := row.Scan(&c.ID, &c.UserID, &c.Name, &c.Host, &c.Port, &c.Protocol,
		&username, &hash, &ssl, &desc, &active, &created, &updated, &last); err != nil {
		return nil, err
	}
	c.Username, c.PasswordHash, c.Description = username.String, hash.String, desc.String
	c.SSL, c.Active = ssl != 0, active != 0
	if t, err := time.Parse(time.RFC3339, created.String); err == nil {
		c.CreatedAt = t
	}
	if t, err := time.Parse(time.RFC3339, updated.String); err == nil {
		c.UpdatedAt = t
	}
	if last.Valid {
		if t, err := time.Parse(time.RFC3339, last.String); err == nil {
			c.LastConn = &t
		}
	}
	return &c, nil
}

// ListConnections returns all saved connections for a user.
func (d *DB) ListConnections(userID string) ([]store.Connection, error) {
	rows, err := d.sql.Query(`SELECT id,user_id,name,host,port,protocol,username,password_hash,ssl,description,active,created_at,updated_at,last_connected FROM connection WHERE user_id=? ORDER BY name`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.Connection
	for rows.Next() {
		c, err := scanConn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// GetConnection fetches one connection by id (user-scoped).
func (d *DB) GetConnection(userID, id string) (*store.Connection, error) {
	row := d.sql.QueryRow(`SELECT id,user_id,name,host,port,protocol,username,password_hash,ssl,description,active,created_at,updated_at,last_connected FROM connection WHERE user_id=? AND id=?`, userID, id)
	c, err := scanConn(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return c, err
}

// UpsertConnection creates or replaces a connection row.
func (d *DB) UpsertConnection(userID string, in store.ConnectionInput, id string, passwordHash *string) (*store.Connection, error) {
	if id == "" {
		id = uuid.NewString()
	}
	existing, err := d.GetConnection(userID, id)
	if err != nil {
		return nil, err
	}
	hash := ""
	if passwordHash != nil {
		hash = *passwordHash
	} else if existing != nil {
		hash = existing.PasswordHash
	}
	ts := now()
	created := ts
	if existing != nil && !existing.CreatedAt.IsZero() {
		created = existing.CreatedAt.UTC().Format(time.RFC3339)
	}
	active := 0
	if existing != nil && existing.Active {
		active = 1
	}
	ssl := 0
	if in.SSL {
		ssl = 1
	}
	_, err = d.sql.Exec(`INSERT INTO connection(id,user_id,name,host,port,protocol,username,password_hash,ssl,description,active,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET user_id=excluded.user_id,name=excluded.name,host=excluded.host,port=excluded.port,protocol=excluded.protocol,username=excluded.username,password_hash=excluded.password_hash,ssl=excluded.ssl,description=excluded.description,updated_at=excluded.updated_at`,
		id, userID, in.Name, in.Host, in.Port, in.Protocol, nullIfEmpty(in.Username), nullIfEmpty(hash), ssl, nullIfEmpty(in.Description), active, created, ts)
	if err != nil {
		return nil, err
	}
	return d.GetConnection(userID, id)
}

// SetActiveConnection marks one connection active and clears the rest.
func (d *DB) SetActiveConnection(userID, id string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE connection SET active=0,updated_at=? WHERE user_id=?`, now(), userID); err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE connection SET active=1,updated_at=? WHERE user_id=? AND id=?`, now(), userID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

// DeleteConnection removes a connection row, reporting whether it existed.
func (d *DB) DeleteConnection(userID, id string) (bool, error) {
	res, err := d.sql.Exec(`DELETE FROM connection WHERE user_id=? AND id=?`, userID, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// TouchLastConnected stamps a successful connect (server-authoritative time).
func (d *DB) TouchLastConnected(userID, id string) error {
	_, err := d.sql.Exec(`UPDATE connection SET last_connected=?,updated_at=? WHERE user_id=? AND id=?`, now(), now(), userID, id)
	return err
}

// AppendAudit appends one audit event.
func (d *DB) AppendAudit(userID, actor, action, ipAddress, detailJSON string) error {
	_, err := d.sql.Exec(`INSERT INTO audit_log(id,timestamp,user_id,actor,action,ip_address,detail) VALUES(?,?,?,?,?,?,?)`,
		uuid.NewString(), now(), nullIfEmpty(userID), actor, action, nullIfEmpty(ipAddress), nullIfEmpty(detailJSON))
	return err
}

// GetConfig fetches one app-config payload by dotted key.
func (d *DB) GetConfig(fullKey string) (string, bool, error) {
	var payload sql.NullString
	err := d.sql.QueryRow(`SELECT payload FROM app_config WHERE name=?`, fullKey).Scan(&payload)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return payload.String, true, nil
}

// SetConfig creates or updates one app-config entry.
func (d *DB) SetConfig(fullKey, payloadJSON, category, updatedBy string) error {
	_, err := d.sql.Exec(`INSERT INTO app_config(name,payload,category,updated_at,updated_by) VALUES(?,?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET payload=excluded.payload,category=excluded.category,updated_at=excluded.updated_at,updated_by=excluded.updated_by`,
		fullKey, payloadJSON, nullIfEmpty(category), now(), nullIfEmpty(updatedBy))
	return err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
