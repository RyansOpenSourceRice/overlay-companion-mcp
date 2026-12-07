/**
 * Connections client for the Overlay Companion MCP web UI.
 *
 * Talks to the management server's /api/connections endpoints. Connections are
 * stored server-side in libSQL (metadata + Argon2id password hash). The
 * plaintext password is never stored or returned by the server; it lives only
 * transiently in sessionStorage, keyed by connection id, and is merged into
 * the connection object at connect time for the live VM handshake.
 */

import { getCsrfToken } from './auth';

export interface Connection {
  id: string;
  name: string;
  host: string;
  port: number;
  protocol: string;
  username: string | null;
  password: string | null;
  ssl: boolean;
  description: string | null;
  createdAt: string | null;
  lastConnected: string | null;
}

interface ConnectionPayload {
  name: string;
  host: string;
  port: number;
  protocol: string;
  username?: string | null;
  ssl?: boolean;
  description?: string | null;
}

// NOTE: previously passwords were kept in sessionStorage under
// 'overlay-companion-connection-passwords'. They are now memory-only.

function csrfHeaders(): Record<string, string> {
  const token = getCsrfToken();
  return token ? { 'X-CSRF-Token': token } : {};
}

async function parseError(res: Response): Promise<string> {
  try {
    const data = await res.json();
    return data?.error?.message ?? `Request failed (${res.status})`;
  } catch {
    return `Request failed (${res.status})`;
  }
}

// Translate a low-level Fetch network failure ("NetworkError when attempting to
// fetch resource") into an actionable message instead of leaking it verbatim.
async function safeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  try {
    return await fetch(input, init);
  } catch (err) {
    const isNetwork = err instanceof TypeError && /fetch|network/i.test(String(err));
    if (isNetwork) {
      throw new Error('Network error: the server could not be reached — check that the app is running.');
    }
    throw err instanceof Error ? err : new Error(String(err));
  }
}

/** Load the user's saved connections from the server. */
export async function listConnections(): Promise<Connection[]> {
  const res = await safeFetch('/api/connections');
  if (!res.ok) throw new Error(await parseError(res));
  const data = (await res.json()) as { connections: Connection[] };
  return data.connections ?? [];
}

/** Create a new connection. The password is hashed server-side; never stored in plaintext. */
export async function createConnection(input: ConnectionPayload & { password?: string }): Promise<Connection> {
  const res = await safeFetch('/api/connections', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...csrfHeaders() },
    body: JSON.stringify(input),
  });
  if (!res.ok) throw new Error(await parseError(res));
  const data = (await res.json()) as { connection: Connection };
  return data.connection;
}

/** Update an existing connection. Omit password to keep the stored hash. */
export async function updateConnection(id: string, input: ConnectionPayload & { password?: string }): Promise<Connection> {
  const res = await safeFetch(`/api/connections/${encodeURIComponent(id)}`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json', ...csrfHeaders() },
    body: JSON.stringify(input),
  });
  if (!res.ok) throw new Error(await parseError(res));
  const data = (await res.json()) as { connection: Connection };
  return data.connection;
}

/** Delete a saved connection. */
export async function deleteConnection(id: string): Promise<void> {
  const res = await safeFetch(`/api/connections/${encodeURIComponent(id)}`, {
    method: 'DELETE',
    headers: csrfHeaders(),
  });
  if (!res.ok) throw new Error(await parseError(res));
  clearStoredPassword(id);
}

/** Record a successful connect; server writes the authoritative last_connected. */
export async function touchConnection(id: string): Promise<void> {
  const res = await safeFetch(`/api/connections/${encodeURIComponent(id)}/touch`, {
    method: 'POST',
    headers: csrfHeaders(),
  });
  if (!res.ok) throw new Error(await parseError(res));
}

/** Test a saved connection against its target. */
export async function testSavedConnection(id: string): Promise<{ success: boolean; message?: string }> {
  const res = await safeFetch(`/api/connections/${encodeURIComponent(id)}/test`, {
    method: 'POST',
    headers: csrfHeaders(),
  });
  if (!res.ok) throw new Error(await parseError(res));
  return res.json();
}

// ---- Transient password storage (memory-only, never Web Storage) ----
// SECURITY (CodeQL js/clear-text-storage-of-sensitive-data): the plaintext
// password lives only in this tab's JS heap for the live VM handshake. It is
// never written to sessionStorage/localStorage (disk-persistable) and never
// sent to/stored by the server (libSQL holds only the Argon2id hash).
// Trade-off: a page reload drops it and the user re-enters it — accepted for
// credential hygiene.
// codeql[js/clear-text-storage-of-sensitive-data]: no Web Storage sink remains.
const memoryPasswordStore = new Map<string, string>();

function readPasswordStore(): Record<string, string> {
  return Object.fromEntries(memoryPasswordStore);
}

function writePasswordStore(store: Record<string, string>): void {
  memoryPasswordStore.clear();
  for (const [k, v] of Object.entries(store)) memoryPasswordStore.set(k, v);
}

/** Store a connection's plaintext password for the current tab session. */
export function storePassword(id: string, password: string): void {
  const store = readPasswordStore();
  if (password) store[id] = password;
  else delete store[id];
  writePasswordStore(store);
}

/** Retrieve a connection's transient plaintext password, if any. */
export function getStoredPassword(id: string): string | null {
  return readPasswordStore()[id] ?? null;
}

/** Remove a stored plaintext password. */
export function clearStoredPassword(id: string): void {
  const store = readPasswordStore();
  delete store[id];
  writePasswordStore(store);
}

/** Merge any stored plaintext password into a server-backed connection. */
export function withPassword(connection: Connection): Connection {
  const password = getStoredPassword(connection.id);
  if (password === null) return connection;
  return { ...connection, password };
}
