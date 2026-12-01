// Remote sign-in: the client app's half of the authorize flow. The tab keeps a
// random PKCE verifier and a random `state` in its own sessionStorage, sends
// only the verifier's S256 challenge and the `state` to the host GUI's
// authorize page in a top-level navigation, and later redeems the one-time
// `#code=` the host sends back to the app's callback together with the
// verifier. No token is ever placed in a URL or in a persistent store.

import { ApiRequestError } from '@moduleforge/core-gui';
import { discoverAuthHost } from './auth-host';
import {
  getStoredSignInAttempt,
  isSafeReturnPath,
  setStoredSignIn,
  setStoredSignInAttempt,
  type AuthHostInfo,
} from './config';
import { beginHandoff, generateSignInState } from './handoff';

/**
 * A sign-in started automatically (an expired session, a protected page) is
 * refused when this tab already started one within this window: the host round
 * trip normally completes in seconds, so a second automatic start that soon
 * means the sign-in is not taking hold and would otherwise loop forever.
 */
export const AUTOMATIC_SIGN_IN_WINDOW_MS = 30_000;

/** `ApiRequestError.code` of a refused automatic sign-in (a suspected loop). */
export const SIGN_IN_LOOP_CODE = 'users.sign_in_loop';

/** `ApiRequestError.code` of a remote sign-in that could not start. */
export const SIGN_IN_UNAVAILABLE_CODE = 'users.sign_in_unavailable';

export interface SignInOptions {
  /**
   * Site-relative path the tab resumes at once signed in. Defaults to the
   * current `pathname + search`. A value `isSafeReturnPath` rejects is
   * replaced by `'/'`.
   */
  returnPath?: string;
  /**
   * Set by library code that starts a sign-in without a user action. An
   * automatic start is refused with `SIGN_IN_LOOP_CODE` when this tab started
   * one less than `AUTOMATIC_SIGN_IN_WINDOW_MS` ago. Leave unset for a
   * user-initiated sign-in, which is never refused.
   */
  automatic?: boolean;
}

/** The outcome of `signIn()`. */
export type SignInResult =
  /** This deployment is its own host: show `LoginForm`. No state is stored and no navigation happens. */
  | { mode: 'local' }
  /** The tab is navigating to the host's authorize page. */
  | { mode: 'remote'; authorizeUrl: string };

function currentPath(): string {
  if (typeof window === 'undefined') return '/';
  return window.location.pathname + window.location.search;
}

function safeReturnPath(candidate: string | undefined): string {
  const value = candidate ?? currentPath();
  return isSafeReturnPath(value) ? value : '/';
}

/**
 * Builds the host authorize URL:
 * `authorizeUrl?client_id=&code_challenge=&code_challenge_method=S256&state=`.
 */
export function buildAuthorizeUrl(
  host: Extract<AuthHostInfo, { mode: 'remote' }>,
  challenge: string,
  state: string,
): string {
  const url = new URL(host.authorizeUrl);
  url.searchParams.set('client_id', host.clientId);
  url.searchParams.set('code_challenge', challenge);
  url.searchParams.set('code_challenge_method', 'S256');
  url.searchParams.set('state', state);
  return url.toString();
}

/**
 * Starts the remote sign-in against an already-discovered host: generates a
 * fresh verifier and `state`, stores them and the safe return path in this
 * tab's sessionStorage, and navigates the tab to the host's authorize page.
 * Resolves with the URL navigated to. A tab has one pending sign-in; starting
 * another replaces the earlier verifier and `state`.
 */
export async function startRemoteSignIn(
  host: Extract<AuthHostInfo, { mode: 'remote' }>,
  options: SignInOptions = {},
): Promise<string> {
  if (typeof window === 'undefined') {
    throw new ApiRequestError(
      SIGN_IN_UNAVAILABLE_CODE,
      'Sign-in needs a browser window.',
      0,
    );
  }
  const now = Date.now();
  if (options.automatic) {
    const last = getStoredSignInAttempt();
    if (last !== null && now - last >= 0 && now - last < AUTOMATIC_SIGN_IN_WINDOW_MS) {
      throw new ApiRequestError(
        SIGN_IN_LOOP_CODE,
        'Signing in did not complete. Try signing in again.',
        401,
      );
    }
  }
  const returnPath = safeReturnPath(options.returnPath);
  const state = generateSignInState();
  // `beginHandoff` stores the verifier for this tab only and returns the
  // challenge; nothing is stored until the challenge has been computed.
  const challenge = await beginHandoff();
  setStoredSignIn(state, returnPath);
  setStoredSignInAttempt(now);
  const target = buildAuthorizeUrl(host, challenge, state);
  window.location.assign(target);
  return target;
}

/**
 * The sign-in entry point. Discovers the host (`GET /v1/auth/host`, cached for
 * the page lifetime) and branches on it:
 *
 * - `local`: nothing happens; resolves `{ mode: 'local' }` and the caller shows
 *   `LoginForm`, whose sign-in names the app itself.
 * - `remote`: runs {@link startRemoteSignIn} and resolves `{ mode: 'remote' }`
 *   as the tab navigates away.
 *
 * Rejects with an `ApiRequestError` when discovery fails or answers an
 * unacceptable host, and when an `automatic` start is refused as a loop.
 */
export async function signIn(options: SignInOptions = {}): Promise<SignInResult> {
  const host = await discoverAuthHost();
  if (host.mode === 'local') return { mode: 'local' };
  const authorizeUrl = await startRemoteSignIn(host, options);
  return { mode: 'remote', authorizeUrl };
}
