# Go backend (side-by-side migration target)

Per Ryan's preferences §9 Go is the permanent backend default; C# migrates
away over time. This module is the landing zone:

- `cmd/overlay-mcp` — Streamable HTTP MCP server (`/` and `/mcp`, plus
  `/health` and `/config`). Run: `go run ./cmd/overlay-mcp -db :memory:`
  (or `LIBSQL_URL=file:/data/companion.db` for the shared embedded file).
- `internal/mcp` — annotation tools (`take_screenshot`, `draw_overlay`,
  `remove_overlay`, `list_overlays`, `get_display_info`, `set_clipboard`,
  `get_clipboard`) + connection tools (`list/add/test/remove` +
  `set_active_connection`, CRUD + probe over `store.Store`).
- `internal/overlay` — overlay state, display-ownership gate, modes
  (annotation, not autopilot).
- `internal/capture` — screenshots via `grim` (same tool as the C# server).
- `internal/store` — the `Store` driver interface (prefs §9 driver
  abstraction: handlers depend on this, never on a driver).
- `internal/store/sqlite` — embedded SQLite driver on the canonical schema
  (`infra/libsql/schema/001_init.sql`), same file layout as the TS
  `LibSqlStore` so both servers can share one database file.
- `internal/auth` — embedded BetterAuth-equivalent: Argon2id passwords
  (≥12 chars), DB sessions (hash-only + CSRF), TOTP + backup codes
  (`pquerna/otp`), passkeys (`go-webauthn`), opt-in OIDC
  (`x/oauth2` + JWKS-verified ID tokens). No external IdP required;
  any OIDC issuer (Authentik/Zitadel/Keycloak) links to a local user.
  Tables in `internal/auth/schema.sql` (`auth_*`, separate from Better
  Auth's Kysely tables during side-by-side). HTTP API in
  `internal/auth/http.go`, mounted by `cmd/overlay-mcp` at `/api/auth/*`
  (same paths as the TS layer; `oc_session` cookie so both stacks run
  side-by-side): status/register/login/logout/me/delete-account,
  totp/{begin,confirm,verify}, passkey register/login begin/finish,
  oidc/begin+callback. Login step-ups to TOTP when enrolled.

## Status

- MCP annotation tools: ported and smoke-tested (initialize → tools/list →
  tools/call over Streamable HTTP).
- Connection-management tools (add/list/test/…) and the management API
  (settings, auth, chat, KasmVNC proxy, TLS): still served by the C# MCP
  server (`src/`) and the TS management server (`infra/server/`). They move
  here once `internal/auth` (task 5) lands, so sessions stay valid across
  the cutover.
- Rust clipboard bridge (`apps/clipboard-bridge-rust`) and C# Playwright
  tests (`tests/playwright-csharp`) are unchanged. KasmVNC compose is
  unchanged. The TS React web frontend (`infra/web`) is unchanged.

## Verify

```bash
cd backend
go build ./... && go vet ./... && go test ./...
go run ./cmd/overlay-mcp -port 3101 -db :memory: # then curl :3101/health
```
