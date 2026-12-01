import { afterEach, beforeEach, describe, expect, test } from 'bun:test';
import { act, cleanup, render, waitFor } from '@testing-library/react';
import React from 'react';
import { jwtFixture } from '../test-support/jwt';
import { AuthCallbackPage } from '../components/auth-callback-page';
import { createUsersClient } from './api';
import { AuthProvider, useAuth, type AuthContextValue } from './auth-context';
import {
  configureUsersApi,
  getStoredHandoffVerifier,
  getStoredProfileUuid,
  getStoredRefreshToken,
  getStoredSignInState,
  getStoredToken,
  setStoredHandoffVerifier,
  setStoredSignIn,
} from './config';
import { PROFILE_A, tokenResponse, USER_VIEW } from '../test-support/users-fixtures';
import {
  APP_ORIGIN,
  AUTHORIZE_URL,
  HOST_ORIGIN,
  REMOTE_DISCOVERY,
  errorReply,
  mockFetch,
  resetAll,
  spyOnLocalStorage,
  stubLocation,
  type Handler,
  type LocationStub,
  type RecordedCall,
} from '../test-support/remote-host';

// Singleton and managed mode run the same users-gui code; the host discovery
// answer is the only input that differs. One test runs the sign-in entry under
// both answers, and one runs the callback and a refresh against stubbed host
// responses.

const originalFetch = globalThis.fetch;
const realBroadcastChannel = (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel;
const realReplaceState = window.history.replaceState;

let storage: ReturnType<typeof spyOnLocalStorage>;
let location: LocationStub | null;

beforeEach(() => {
  storage = spyOnLocalStorage();
  location = null;
  configureUsersApi({ baseUrl: APP_ORIGIN });
  (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = undefined;
});

afterEach(() => {
  cleanup();
  window.history.replaceState = realReplaceState;
  storage.restore();
  location?.restore();
  globalThis.fetch = originalFetch;
  (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = realBroadcastChannel;
  window.location.hash = '';
  resetAll();
});

/** base64url of the SHA-256 of `verifier`: the PKCE S256 challenge. */
async function s256(verifier: string): Promise<string> {
  const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(verifier)));
  let bin = '';
  for (const b of digest) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

interface Mounted {
  auth: () => AuthContextValue;
  navigations: string[];
}

function mountProvider(): Mounted {
  let latest: AuthContextValue | null = null;
  const navigations: string[] = [];
  function Capture() {
    latest = useAuth();
    return null;
  }
  render(
    <AuthProvider onNavigate={(p) => navigations.push(p)}>
      <Capture />
    </AuthProvider>,
  );
  return {
    auth: () => {
      if (!latest) throw new Error('provider has not rendered');
      return latest;
    },
    navigations,
  };
}

const ids = (calls: RecordedCall[]): string[] => calls.map((c) => `${c.method} ${c.origin}${c.path}`);

describe('the sign-in entry under local and remote discovery', () => {
  test('a local answer leaves the local path unchanged; a remote answer navigates to authorize with a bound challenge', async () => {
    // Local: the login form's path. Nothing is stored and the tab does not leave.
    location = stubLocation(`${APP_ORIGIN}/boards/7`);
    configureUsersApi({ unauthenticatedReturnParam: 'return' });
    const localCalls = mockFetch({ 'GET /v1/auth/host': () => ({ mode: 'local' }) });
    const local = mountProvider();
    await waitFor(() => expect(local.auth().isLoading).toBe(false));
    await act(async () => {
      await local.auth().signIn();
    });
    expect(local.auth().authHost?.mode).toBe('local');
    expect(local.navigations).toEqual(['/auth/login?return=%2Fboards%2F7']);
    expect(location.assigned).toEqual([]);
    expect(ids(localCalls)).toEqual([`GET ${APP_ORIGIN}/v1/auth/host`]);
    expect(getStoredHandoffVerifier()).toBeNull();
    expect(getStoredSignInState()).toBeNull();
    expect(storage.writes).toEqual([]);

    // The local path still signs in against the app's own API with no host hop.
    cleanup();
    const loginCalls = mockFetch({
      'POST /v1/auth/login': () => tokenResponse({ access_token: jwtFixture('own'), refresh_token: 'r-own' }),
    });
    await createUsersClient({ baseUrl: APP_ORIGIN }).auth.login('ada@example.test', 'pw', { app: 'app-todo' });
    expect(ids(loginCalls)).toEqual([`POST ${APP_ORIGIN}/v1/auth/login`]);
    expect(loginCalls[0]!.body).toMatchObject({ email: 'ada@example.test', app: 'app-todo' });
    expect(getStoredRefreshToken()).toBe('r-own');

    cleanup();
    resetAll();
    configureUsersApi({ baseUrl: APP_ORIGIN });
    // Remote: the tab navigates to the host's authorize page, and the challenge it
    // sends is the S256 of the verifier it keeps in this tab.
    location.restore();
    location = stubLocation(`${APP_ORIGIN}/boards/7`);
    const remoteCalls = mockFetch({ 'GET /v1/auth/host': () => REMOTE_DISCOVERY });
    const remote = mountProvider();
    await waitFor(() => expect(remote.auth().isLoading).toBe(false));
    await act(async () => {
      await remote.auth().signIn({ returnPath: '/boards/3' });
    });
    expect(remote.navigations).toEqual([]);
    expect(location.assigned).toHaveLength(1);
    const target = new URL(location.assigned[0]!);
    expect(`${target.origin}${target.pathname}`).toBe(AUTHORIZE_URL);
    expect(target.searchParams.get('client_id')).toBe(REMOTE_DISCOVERY.client_id);
    expect(target.searchParams.get('code_challenge_method')).toBe('S256');
    const verifier = getStoredHandoffVerifier();
    expect(verifier).not.toBeNull();
    expect(target.searchParams.get('code_challenge')).toBe(await s256(verifier!));
    expect(target.searchParams.get('state')).toBe(getStoredSignInState());
    expect(target.searchParams.get('code_challenge')).not.toBe(verifier);
    expect(ids(remoteCalls)).toEqual([`GET ${APP_ORIGIN}/v1/auth/host`]);
  });
});

describe('the callback and a refresh against stubbed host responses', () => {
  test('the callback redeems at the host, the app call refreshes at the host, and the retry succeeds with the rotated token', async () => {
    const VERIFIER = 'v'.repeat(43);
    const STATE = 'state-1';
    const challenge = await s256(VERIFIER);
    setStoredHandoffVerifier(VERIFIER);
    setStoredSignIn(STATE, '/boards/7');
    window.location.hash = `#code=code-1&state=${STATE}`;

    const issued = jwtFixture('child-1');
    const rotated = jwtFixture('child-2');
    // The app API accepts the issued token until the test expires it.
    let issuedExpired = false;
    let appCalls = 0;
    const handlers: Record<string, Handler> = {
      'GET /v1/auth/host': () => REMOTE_DISCOVERY,
      'GET /v1/session': () => ({ session: tokenResponse().session, profile: PROFILE_A, profiles: [PROFILE_A] }),
      // The host binds the code to the challenge the tab sent: only the verifier
      // of that challenge redeems it.
      'POST /v1/auth/handoff': async (call) => {
        const body = call.body as { code: string; verifier: string };
        if (body.code !== 'code-1' || (await s256(body.verifier)) !== challenge) return errorReply(401, 'users.invalid_credentials');
        return tokenResponse({ access_token: issued, refresh_token: 'r-1' });
      },
      'POST /v1/auth/token': (call) => {
        const body = call.body as { grant_type: string; refresh_token: string };
        if (body.grant_type !== 'refresh_token' || body.refresh_token !== 'r-1') return errorReply(401, 'users.session_revoked');
        return tokenResponse({ access_token: rotated, refresh_token: 'r-2' });
      },
      // Once expired, the app API refuses the issued token and accepts the rotated one.
      'GET /v1/me': (call) => {
        appCalls++;
        const bearer = call.headers['Authorization'];
        const ok = bearer === `Bearer ${rotated}` || (bearer === `Bearer ${issued}` && !issuedExpired);
        return ok ? USER_VIEW : errorReply(401, 'unauthenticated');
      },
    };
    const calls = mockFetch(handlers);

    const completed: string[] = [];
    const errors: string[] = [];
    let latest: AuthContextValue | null = null;
    function Capture() {
      latest = useAuth();
      return null;
    }
    render(
      <AuthProvider>
        <Capture />
        <AuthCallbackPage onComplete={(p) => completed.push(p)} onError={(m) => errors.push(m)} />
      </AuthProvider>,
    );
    await waitFor(() => expect(completed).toEqual(['/boards/7']));
    expect(errors).toEqual([]);
    expect(getStoredToken()).toBe(issued);
    expect(getStoredRefreshToken()).toBe('r-1');
    expect(getStoredProfileUuid()).toBe(PROFILE_A.uuid);
    expect(getStoredHandoffVerifier()).toBeNull();
    expect(window.location.hash).toBe('');
    // The provider's own hydration of the user has settled before the token expires.
    await waitFor(() => expect((latest as AuthContextValue | null)?.user).not.toBeNull());

    const handoff = calls.filter((c) => c.path === '/v1/auth/handoff');
    expect(handoff).toHaveLength(1);
    expect(handoff[0]!.origin).toBe(HOST_ORIGIN);
    expect(handoff[0]!.credentials).toBe('omit');

    calls.length = 0;
    appCalls = 0;
    issuedExpired = true;
    let me: { uuid: string } | null = null;
    await act(async () => {
      me = await createUsersClient({ baseUrl: APP_ORIGIN }).me.get();
    });
    expect((me as { uuid: string } | null)?.uuid).toBe(USER_VIEW.uuid);
    expect(ids(calls)).toEqual([
      `GET ${APP_ORIGIN}/v1/me`,
      `POST ${HOST_ORIGIN}/v1/auth/token`,
      `GET ${APP_ORIGIN}/v1/me`,
    ]);
    expect(appCalls).toBe(2);
    expect(calls[0]!.headers['Authorization']).toBe(`Bearer ${issued}`);
    expect(calls[2]!.headers['Authorization']).toBe(`Bearer ${rotated}`);
    expect(calls[1]!.body).toMatchObject({ grant_type: 'refresh_token', refresh_token: 'r-1' });
    expect(calls.every((c) => c.credentials === 'omit')).toBe(true);
    expect(getStoredToken()).toBe(rotated);
    expect(getStoredRefreshToken()).toBe('r-2');
    // No token or refresh token reached a persistent store.
    expect(storage.writes).toEqual([]);
    expect(localStorage.length).toBe(0);
  });
});
