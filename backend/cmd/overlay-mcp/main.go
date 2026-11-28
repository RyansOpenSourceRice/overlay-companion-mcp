// Command overlay-mcp is the Go MCP server for Overlay Companion.
//
// It serves the annotation tool surface (take_screenshot, draw_overlay,
// overlays, display info, clipboard) over Streamable HTTP — the same endpoint
// shape as the C# server (POST / plus a /mcp alias) — alongside /health and
// /config. It opens the canonical libSQL schema on boot, sharing the database
// file with the TypeScript management server during the side-by-side Go
// migration (prefs §9: Go is the permanent backend default).
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"path/filepath"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/auth"
	gomcp "github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/mcp"
	"github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/overlay"
	"github.com/RyansOpenSourceRice/overlay-companion-mcp/backend/internal/store/sqlite"
)

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// resolveSchemaPath accepts an absolute path, a CWD-relative path, or a
// repo-root-relative path (walk up until infra/libsql/schema is found).
func resolveSchemaPath(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	if _, err := os.Stat(p); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	dir, err := os.Getwd()
	if err != nil {
		return p
	}
	for {
		cand := filepath.Join(dir, p)
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return p
		}
		dir = parent
	}
}

func main() {
	port := flag.String("port", envOr("PORT", envOr("OC_PORT", "3000")), "HTTP listen port (PORT/OC_PORT)")
	dbPath := flag.String("db", "", "SQLite file path (default LIBSQL_URL file: path or /data/companion.db)")
	schemaPath := flag.String("schema", envOr("LIBSQL_SCHEMA", "infra/libsql/schema/001_init.sql"), "Path to canonical schema SQL")
	flag.Parse()

	// Resolve the database file: explicit -db, else file: URL in LIBSQL_URL,
	// else the embedded default. Remote libsql:// / http(s):// URLs need the
	// future Turso-remote driver; fail loudly instead of misreading them.
	dsn := *dbPath
	if dsn == "" {
		url := envOr("LIBSQL_URL", "file:/data/companion.db")
		switch {
		case url == ":memory:":
			dsn = ":memory:"
		case len(url) > 5 && url[:5] == "file:":
			dsn = url[5:]
		default:
			log.Fatalf("remote database %q needs the Turso-remote driver (not yet implemented); use a file: URL", url)
		}
	}
	if dsn != ":memory:" && !filepath.IsAbs(dsn) {
		if abs, err := filepath.Abs(dsn); err == nil {
			dsn = abs
		}
	}

	schemaSQL, err := os.ReadFile(resolveSchemaPath(*schemaPath))
	if err != nil {
		log.Fatalf("read schema %s: %v", *schemaPath, err)
	}
	st, err := sqlite.Open(dsn, string(schemaSQL))
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()
	if err := st.ApplyAuthSchema(); err != nil {
		log.Fatalf("apply auth schema: %v", err)
	}
	log.Printf("store ready: %s", dsn)

	overlays := overlay.NewService()
	mcpServer := gomcp.NewServer(&gomcp.Deps{
		Overlays:           overlays,
		Store:              st,
		ClipboardBridgeURL: envOr("CLIPBOARD_BRIDGE_URL", ""),
	})
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return mcpServer }, nil)

	authSvc := auth.NewService(st, auth.Config{
		AdminEmail:   envOr("ADMIN_EMAIL", ""),
		RPID:         envOr("PASSKEY_RP_ID", ""),
		OIDCIssuer:   envOr("OIDC_ISSUER", ""),
		OIDCClientID: envOr("OIDC_CLIENT_ID", ""),
	})
	authHandler := &auth.Handler{Svc: authSvc, CookieSecure: envOr("COOKIE_SECURE", "true") == "true"}

	mux := http.NewServeMux()
	mux.Handle("/", handler)
	mux.Handle("/mcp", handler)
	authHandler.RegisterRoutes(mux)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "healthy",
			"services": map[string]any{
				"mcp_server":      "running",
				"overlay_service": "running",
				"backend":         "go",
			},
		})
	})
	mux.HandleFunc("/config", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"mcpServers": map[string]any{
				"overlay_companion": map[string]any{
					"url":         "http://localhost:" + *port + "/",
					"description": "AI-assisted screen interaction (Go backend)",
				},
			},
		})
	})

	addr := "0.0.0.0:" + *port
	log.Printf("overlay-mcp (go) listening on http://%s/ (MCP at / and /mcp)", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}
