import { afterEach, beforeEach, describe, expect, test } from 'bun:test';
import { ApiRequestError } from '@moduleforge/core-gui';
import {
  AUTOMATIC_SIGN_IN_WINDOW_MS,
  SIGN_IN_LOOP_CODE,
  buildAuthorizeUrl,
  signIn,
  startRemoteSignIn,
} from './remote-sign-in';
import {
  configureUsersApi,
  getStoredHandoffVerifier,
  getStoredSignInReturnPath,
  getStoredSignInState,
  setStoredRefreshToken,
  setStoredToken,
} from './config';
import { computeHandoffChallenge } from './handoff';
import {
  APP_ORIGIN,
  AUTHORIZE_URL,
  HOST_ORIGIN,
  REMOTE_DISCOVERY,
  mockFetch,
  resetAll,
  spyOnLocalStorage,
  stubLocation,
  type LocationStub,
} from '../test-support/remote-host';

const originalFetch = globalThis.fetch;
const REMOTE = {
  mode: 'remote' as const,
  apiBaseUrl: HOST_ORIGIN,
  authorizeUrl: AUTHORIZE_URL,
  clientId: 'app-todo',
};

let location: LocationStub;
let storage: ReturnType<typeof spyOnLocalStorage>;

beforeEach(() => {
  location = stubLocation(`${APP_ORIGIN}/boards/7?tab=a#frag`);
  storage = spyOnLocalStorage();
  configureUsersApi({ baseUrl: APP_ORIGIN });
});

afterEach(() => {
  storage.restore();
  location.restore();
  globalThis.fetch = originalFetch;
  resetAll();
});

describe('startRemoteSignIn', () => {
  test('navigates to the authorize page with client_id, an S256 challenge and state', async () => {
    const target = await startRemoteSignIn(REMOTE);
    expect(location.assigned).toEqual([target]);
    const url = new URL(target);
    expect(url.origin + url.pathname).toBe(AUTHORIZE_URL);
    expect([...url.searchParams.keys()]).toEqual([
      'client_id',
      'code_challenge',
      'code_challenge_method',
      'state',
    ]);
    expect(url.searchParams.get('client_id')).toBe('app-todo');
    expect(url.searchParams.get('code_challenge_method')).toBe('S256');
    const verifier = getStoredHandoffVerifier()!;
    expect(url.searchParams.get('code_challenge')).toBe(await computeHandoffChallenge(verifier));
    expect(url.searchParams.get('state')).toBe(getStoredSignInState()!);
  });

  test('uses a 32-byte random verifier and state, fresh on every start', async () => {
    await startRemoteSignIn(REMOTE);
    const first = { verifier: getStoredHandoffVerifier()!, state: getStoredSignInState()! };
    await startRemoteSignIn(REMOTE);
    expect(first.verifier).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(first.state).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(first.verifier).not.toBe(first.state);
    expect(getStoredHandoffVerifier()).not.toBe(first.verifier);
    expect(getStoredSignInState()).not.toBe(first.state);
  });

  test('keeps verifier, state and return path in this tab sessionStorage only', async () => {
    const target = await startRemoteSignIn(REMOTE);
    const verifier = getStoredHandoffVerifier()!;
    const state = getStoredSignInState()!;
    expect(sessionStorage.getItem('auth_token.handoff_verifier')).toBe(verifier);
    expect(sessionStorage.getItem('auth_token.signin_state')).toBe(state);
    expect(sessionStorage.getItem('auth_token.signin_return')).toBe('/boards/7?tab=a');
    // Never a token, and never the verifier, in persistent storage or the URL.
    expect(storage.writes).toEqual([]);
    expect(localStorage.length).toBe(0);
    expect(target).not.toContain(verifier);
    expect(target).not.toContain('#');
  });

  test('stores the safe current path (never the hash) as the return path', async () => {
    await startRemoteSignIn(REMOTE);
    expect(getStoredSignInReturnPath()).toBe('/boards/7?tab=a');
  });

  test('an explicit safe returnPath is kept; an unsafe one becomes /', async () => {
    await startRemoteSignIn(REMOTE, { returnPath: '/boards/9' });
    expect(getStoredSignInReturnPath()).toBe('/boards/9');
    for (const bad of ['//evil.test/x', 'https://evil.test', '/a:b/c', '/\\evil.test']) {
      await startRemoteSignIn(REMOTE, { returnPath: bad });
      expect(getStoredSignInReturnPath()).toBe('/');
    }
  });

  test('a start replaces the previous pending attempt and leaves tokens alone', async () => {
    setStoredToken('tok');
    setStoredRefreshToken('refresh');
    await startRemoteSignIn(REMOTE);
    expect(sessionStorage.getItem('auth_token')).toBe('tok');
    expect(sessionStorage.getItem('auth_token.refresh')).toBe('refresh');
  });

  test('buildAuthorizeUrl encodes its parameters', () => {
    const url = buildAuthorizeUrl(REMOTE, 'c-h_1', 's t&a=te');
    expect(new URL(url).searchParams.get('state')).toBe('s t&a=te');
    expect(url).not.toContain('s t&a=te');
  });
});

describe('automatic sign-in loop guard', () => {
  test('refuses a second automatic start inside the window, before touching state', async () => {
    await startRemoteSignIn(REMOTE, { automatic: true });
    const verifier = getStoredHandoffVerifier();
    const err = (await startRemoteSignIn(REMOTE, { automatic: true }).catch(
      (e: unknown) => e,
    )) as ApiRequestError;
    expect(err).toBeInstanceOf(ApiRequestError);
    expect(err.code).toBe(SIGN_IN_LOOP_CODE);
    expect(location.assigned).toHaveLength(1);
    expect(getStoredHandoffVerifier()).toBe(verifier);
  });

  test('the guard survives a page load because it lives in sessionStorage', async () => {
    await startRemoteSignIn(REMOTE, { automatic: true });
    expect(sessionStorage.getItem('auth_token.signin_attempt')).not.toBeNull();
  });

  test('allows an automatic start once the window has passed', async () => {
    await startRemoteSignIn(REMOTE, { automatic: true });
    sessionStorage.setItem(
      'auth_token.signin_attempt',
      String(Date.now() - AUTOMATIC_SIGN_IN_WINDOW_MS - 1),
    );
    await startRemoteSignIn(REMOTE, { automatic: true });
    expect(location.assigned).toHaveLength(2);
  });

  test('a user-initiated start is never refused, even right after another', async () => {
    await startRemoteSignIn(REMOTE, { automatic: true });
    await startRemoteSignIn(REMOTE);
    expect(location.assigned).toHaveLength(2);
  });

  test('a user-initiated start arms the guard for the automatic ones after it', async () => {
    await startRemoteSignIn(REMOTE);
    const err = await startRemoteSignIn(REMOTE, { automatic: true }).catch((e: unknown) => e);
    expect((err as ApiRequestError).code).toBe(SIGN_IN_LOOP_CODE);
  });
});

describe('signIn', () => {
  test('local mode changes nothing: the caller shows LoginForm', async () => {
    const calls = mockFetch({ 'GET /v1/auth/host': () => ({ mode: 'local' }) });
    expect(await signIn()).toEqual({ mode: 'local' });
    expect(calls).toHaveLength(1);
    expect(location.assigned).toEqual([]);
    expect(getStoredHandoffVerifier()).toBeNull();
    expect(getStoredSignInState()).toBeNull();
  });

  test('remote mode discovers, then navigates to the host authorize page', async () => {
    const calls = mockFetch({ 'GET /v1/auth/host': () => REMOTE_DISCOVERY });
    const result = await signIn({ returnPath: '/boards/3' });
    expect(result.mode).toBe('remote');
    expect(calls).toHaveLength(1);
    expect(calls[0]!.origin).toBe(APP_ORIGIN);
    expect(location.assigned).toHaveLength(1);
    expect(location.assigned[0]!.startsWith(`${AUTHORIZE_URL}?`)).toBe(true);
    expect(getStoredSignInReturnPath()).toBe('/boards/3');
  });

  test('an unacceptable discovery answer sends no navigation and stores nothing', async () => {
    mockFetch({
      'GET /v1/auth/host': () => ({ ...REMOTE_DISCOVERY, authorize_url: 'https://other.test/a' }),
    });
    const err = await signIn().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiRequestError);
    expect(location.assigned).toEqual([]);
    expect(getStoredHandoffVerifier()).toBeNull();
  });
});
