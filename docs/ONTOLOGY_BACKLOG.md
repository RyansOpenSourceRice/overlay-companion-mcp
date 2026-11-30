# Ontology backlog — pending `docs/ontology` updates

Per AGENTS.md the project ontology (`docs/ontology/project.ontology.ttl`,
generated from `docs/ontology/generate.py`) is the decision record. The
November 2026 work below is **not yet folded in** — apply in one regen pass
via the §34 operator workflow (rule-text deltas + serializer canonical pass,
rdflib validate+sort, SHACL), not by hand-editing the `.ttl`.

## Decisions to record

- **License GPL-3.0-or-later → Apache-2.0.** Sole-copyright-holder
  relicense (no external contributors; no GPL-family deps in Go/npm/NuGet/
  Cargo — only MPL-2.0 `golang-lru` under the SQLite driver, compatible).
  Forward-only: published releases stay GPL for those copies. Touched:
  `LICENSE`, `README.md`, `apps/clipboard-bridge-rust/Cargo.toml`,
  `infra/server/package.json` (was incorrectly `MIT`).

- **D-003 (SurrealDB is the only database) → superseded.** libSQL (Turso
  engine) is the only database: embedded `file:/data/companion.db` default,
  `LIBSQL_URL` for Turso Cloud / self-hosted `libsql-server`. Removed:
  `infra/surrealdb/`, Helm `surrealdb.yaml` + `surrealdb-service.yaml`,
  `SURREALDB_*` env/config, SurrealDB CI container in `playwright-tests.yml`.
- **QR-007 (required scanners) → gitleaks → Betterleaks.**
  `.pre-commit-config.yaml` uses `betterleaks/betterleaks@v1.10.1`
  (`id: betterleaks`); the local gitleaks bootstrap hook and
  `Yelp/detect-secrets` are removed. `detect-private-key` stays (hygiene,
  not a secret scanner). v2 (`v2.0.0-rc.x`) is a breaking migration, not an
  upgrade — pin v1 until the v2 migration is scheduled.
- **C-006 (SurrealDB component) → replace with C-006 libSQL.**
  Path `infra/libsql/` + `infra/libsql/schema/001_init.sql`; Helm
  `data-pvc.yaml` + `LIBSQL_URL`/`LIBSQL_AUTH_TOKEN`.
- **New: Go backend (prefs §9).** `backend/` module
  (`github.com/RyansOpenSourceRice/overlay-companion-mcp/backend`):
  Streamable HTTP MCP server, `internal/overlay`, `internal/capture`,
  `internal/store` (Store driver interface) + `internal/store/sqlite`,
  `internal/auth` (embedded BetterAuth-equivalent). Side-by-side with
  `src/` (C#) and `infra/server/` (TS) until cutover.
- **New: driver abstraction (prefs §9).** TS `LibSqlStore` store boundary
  confirmed (no raw driver leaks outside store + Better Auth adapter);
  Go `store.Store` interface with `sqlite` as first driver.
- **D-014 (Better Auth) → extend.** Auth stays on Better Auth (TS) until
  Go `internal/auth` gains HTTP handlers + login-UI wiring; sessions must
  survive the cutover. No external IdP required; OIDC remains opt-in.
- **Auth decision (Go):** embedded `internal/auth` on audited primitives
  (argon2id, pquerna/otp, go-webauthn, x/oauth2 + JWKS JWT) — chosen over
  Authboss (plugin coverage) and Ory Kratos (separate service + DB,
  violates no-external-IdP default).
- **TypeScript 7 blocked:** `infra/server` + `infra/web` pinned to
  `typescript@5.9.3` until typescript-eslint stable and ts-loader support
  TS 7 (both fail on TS 7 today). `infra/web/webpack.config.ts` →
  `webpack.config.cjs` (Node 22 type-stripping broke config loading).
- **Express 4 → 5:** wildcard routes migrated to splat syntax
  (`/api/auth/*splat`, `/*splat`); boot-fatal otherwise.
- **OTel ceiling on net8.0:** OTel 1.20.x is the newest line targeting
  net8.0 (1.21+ needs net10+); Microsoft.*/ System.* pinned to latest
  10.x (11.x needs net9+). Revisit when the runtime moves.
- **Placer/actor model split:** `provider.placer` admin config
  `{ model, baseUrl?, apiKey? }`, per-request `role:'placer'` flag,
  per-turn `turn_stats` SSE event + server log (providerMs/toolMs/tokens).
  Token-spend visibility, not enforcement.
- **Renovate:** added `gomod` manager group (patch automerge, major/minor
  as PRs) for `backend/`.
- **New: CITATION.cff.** `CITATION.cff` (schema 1.2.0, Apache-2.0,
  `version: 2026.11.29.1`, `date-released: 2026-11-29`, no DOI) added
  under CalVer; must be bumped in the release commit before each tag.
- **New: citation-check CI gate.** `.github/workflows/citation-check.yml`:
  every tag push asserts `CITATION.cff` version/date-released match the
  tag and its commit date (read-only, fails with fix instructions —
  tags are immutable so no auto-fix); PRs touching `CITATION.cff` get a
  schema sanity check.
- **Fix: container-registry startup failure (pre-existing since Aug 2025).**
  `toLower()` is not a GitHub expression function — every push failed at
  startup with a workflow-file error. Replaced with a per-job shell step
  computing `REPO_LOWER`/`IMAGE_NAME` (`tr | GITHUB_ENV`); simplified the
  metadata `images:` line to use `matrix.name` (dropped `image_env`).

## Components to add / retire

- Add: `backend/` Go module (+ `cmd/overlay-mcp`, `internal/mcp`,
  `internal/overlay`, `internal/capture`, `internal/store`,
  `internal/store/sqlite`, `internal/auth`).
- Add: Helm `data-pvc.yaml` (libSQL embedded PVC).
- Retire when cutover lands: `src/` (C# MCP server) — keep C# Playwright
  tests until Go E2E parity; keep Rust clipboard bridge permanently.

## Open problems carried forward

- P-006 (per-view URLs) unchanged.
- TS 7 upgrade blocked upstream (typescript-eslint, ts-loader).
- OTel 1.21+ blocked on net8.0 target.
- Betterleaks v2 migration not scheduled.
- E2E still provision-skips on shared runners (see CI backlog).
