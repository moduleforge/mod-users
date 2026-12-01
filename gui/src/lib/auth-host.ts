// Authorization-host discovery. A deployment is either its own host (`local`:
// every call goes to the configured API base URL and sign-in is the local
// login form) or a client app of a host (`remote`: sign-in runs the PKCE
// authorize flow at the host and every session call goes to the host's API).
// `GET /v1/auth/host`, answered by the app's own API, tells which.

import { ApiRequestError } from '@moduleforge/core-gui';
import {
  getApiBaseUrl,
  getAuthHostDiscovery,
  getAuthHostUrl,
  getDiscoveredAuthHost,
  parseAuthHostOrigin,
  parseAuthHostUrl,
  setAuthHostDiscovery,
  setDiscoveredAuthHost,
  type AuthHostInfo,
} from './config';

export type { AuthHostInfo };

const INVALID_HOST = 'users.invalid_auth_host';

function invalidHost(message: string): ApiRequestError {
  return new ApiRequestError(INVALID_HOST, message, 0);
}

/**
 * Checks a discovery body and returns it in client shape. A `remote` answer is
 * accepted only when `api_base_url` is a bare host origin and `authorize_url`
 * a URL, both `https` (`http` only for `localhost` or `*.localhost`), the two
 * share one origin (the host serves its GUI and API from one origin), and
 * `client_id` is a non-empty string. When the app pinned `authHostUrl`, the
 * answered origin must equal it. Anything else throws before any credential
 * could be sent to the named host.
 */
function parseDiscovery(body: unknown): AuthHostInfo {
  if (typeof body !== 'object' || body === null) {
    throw invalidHost('The authorization host discovery answer is malformed.');
  }
  const record = body as Record<string, unknown>;
  if (record.mode === 'local') return { mode: 'local' };
  if (record.mode !== 'remote') {
    throw invalidHost('The authorization host discovery answer has an unknown mode.');
  }
  const apiBaseUrl = parseAuthHostOrigin(record.api_base_url);
  const authorize = parseAuthHostUrl(record.authorize_url);
  const clientId = record.client_id;
  if (apiBaseUrl === null || authorize === null) {
    throw invalidHost(
      'The authorization host must be an https origin (http only for localhost).',
    );
  }
  if (authorize.origin !== apiBaseUrl) {
    throw invalidHost(
      'The authorization host serves its sign-in page from a different origin than its API.',
    );
  }
  if (typeof clientId !== 'string' || clientId === '') {
    throw invalidHost('The authorization host discovery answer names no client.');
  }
  const pinned = getAuthHostUrl();
  if (pinned !== null && pinned !== apiBaseUrl) {
    throw invalidHost(
      'The authorization host differs from the configured authHostUrl.',
    );
  }
  return {
    mode: 'remote',
    apiBaseUrl,
    authorizeUrl: authorize.href,
    clientId,
  };
}

async function fetchAuthHost(): Promise<AuthHostInfo> {
  let response: Response;
  try {
    // Public and cookie-free: no bearer, no ambient credentials.
    response = await fetch(`${getApiBaseUrl()}/v1/auth/host`, {
      headers: { 'Content-Type': 'application/json' },
      credentials: 'omit',
    });
  } catch (err) {
    console.error('[auth-host] discovery network error', err);
    throw new ApiRequestError(
      'network_error',
      'Could not reach the API server. Is it running?',
      0,
    );
  }
  if (!response.ok) {
    throw new ApiRequestError(
      'unknown_error',
      `Authorization host discovery failed with status ${response.status}`,
      response.status,
    );
  }
  let body: unknown;
  try {
    body = await response.json();
  } catch {
    throw invalidHost('The authorization host discovery answer is not JSON.');
  }
  const info = parseDiscovery(body);
  setDiscoveredAuthHost(info);
  return info;
}

/**
 * Asks the app's own API (`GET /v1/auth/host`) which authorization host this
 * deployment uses. The answer is cached for the page lifetime and concurrent
 * callers share one request; a failed request is not cached, so the next call
 * retries. `AuthProvider` and `signIn` call it; an app that uses the client
 * without them and runs as a client app of a host calls it before its first
 * session call (or pins `authHostUrl`), because session calls go to the host
 * only once the host is known. Rejects with an `ApiRequestError`.
 */
export function discoverAuthHost(): Promise<AuthHostInfo> {
  const existing = getAuthHostDiscovery();
  if (existing) return existing;
  const pending = fetchAuthHost();
  setAuthHostDiscovery(pending);
  pending.catch(() => {
    // Only clear our own failed request: a reset may have replaced it.
    if (getAuthHostDiscovery() === pending) setAuthHostDiscovery(null);
  });
  return pending;
}

/** The discovery answer when it has already resolved, else null. */
export function getCachedAuthHost(): AuthHostInfo | null {
  return getDiscoveredAuthHost();
}
