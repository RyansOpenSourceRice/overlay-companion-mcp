// Package store defines the database boundary for the Go backend (prefs §9:
// vendor drivers sit behind a thin project-owned interface so a future swap
// is a localized change). Handlers depend on Store, never on database/sql or
// a driver directly. The first driver is SQLite/libSQL
// (internal/store/sqlite), which speaks the same schema as the TypeScript
// LibSqlStore (infra/libsql/schema/001_init.sql): embedded file by default,
// Turso Cloud / libsql-server via URL when a remote driver is added.
package store

import "time"

// Connection is a saved remote-desktop target (KasmVNC/VNC/RDP).
type Connection struct {
	ID           string
	UserID       string
	Name         string
	Host         string
	Port         int
	Protocol     string
	Username     string
	PasswordHash string
	SSL          bool
	Description  string
	Active       bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
	LastConn     *time.Time
}

// ConnectionInput carries the writable fields for upsert.
type ConnectionInput struct {
	Name        string
	Host        string
	Port        int
	Protocol    string
	Username    string
	Description string
	SSL         bool
}

// Store is the full data-access contract. One method group per table; no raw
// SQL or driver types leak past this boundary.
type Store interface {
	// Connections
	ListConnections(userID string) ([]Connection, error)
	GetConnection(userID, id string) (*Connection, error)
	UpsertConnection(userID string, in ConnectionInput, id string, passwordHash *string) (*Connection, error)
	DeleteConnection(userID, id string) (bool, error)
	SetActiveConnection(userID, id string) error
	TouchLastConnected(userID, id string) error

	// Audit (append-only)
	AppendAudit(userID, actor, action, ipAddress, detailJSON string) error

	// App config (GUI-first settings, §9; secrets redacted by callers)
	GetConfig(fullKey string) (string, bool, error)
	SetConfig(fullKey, payloadJSON, category, updatedBy string) error

	Close() error
}
