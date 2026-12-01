// The authorize page's input: the query a client app's `signIn()` puts on the
// host's authorize URL. The page validates its shape before any network call,
// so a malformed link never reaches the host API.

import type { AuthorizeRequest } from './api';

/** The query values of the authorize URL, as an app's router parsed them. */
export interface AuthorizeQuery {
  client_id?: string | null;
  code_challenge?: string | null;
  code_challenge_method?: string | null;
  state?: string | null;
}

/** An app slug: starts alphanumeric, then letters, digits, `.`, `_` or `-`. */
const CLIENT_ID = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;
/** An unpadded base64url SHA-256 digest: 43 characters. */
const CODE_CHALLENGE = /^[A-Za-z0-9_-]{43}$/;
/** An opaque anti-forgery value in URL-safe characters. */
const STATE = /^[A-Za-z0-9._~-]{1,256}$/;

/**
 * The authorize request the query describes, or null when any value is
 * missing or malformed: `client_id` an app slug, `code_challenge` a 43
 * character unpadded base64url string, `code_challenge_method` exactly
 * `S256`, `state` 1 to 256 URL-safe characters.
 */
export function parseAuthorizeQuery(query: AuthorizeQuery): AuthorizeRequest | null {
  const { client_id, code_challenge, code_challenge_method, state } = query;
  if (typeof client_id !== 'string' || !CLIENT_ID.test(client_id)) return null;
  if (typeof code_challenge !== 'string' || !CODE_CHALLENGE.test(code_challenge)) return null;
  if (code_challenge_method !== 'S256') return null;
  if (typeof state !== 'string' || !STATE.test(state)) return null;
  return { client_id, code_challenge, code_challenge_method: 'S256', state };
}
