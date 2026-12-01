import { afterEach, beforeEach, describe, expect, test } from 'bun:test';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import React from 'react';
import { jwtFixture } from '../test-support/jwt';
import { RequireAuth } from '../components/require-auth';
import { AuthProvider, useAuth, type AuthContextValue } from './auth-context';
import {
  configureUsersApi,
  getStoredHandoffVerifier,
  getStoredProfileUuid,
  getStoredRefreshToken,
  getStoredSignInState,
  getStoredToken,
  setStoredHandoffVerifier,
  setStoredProfileUuid,
  setStoredRefreshToken,
  setStoredToken,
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

const originalFetch = globalThis.fetch;
const realBroadcastChannel = (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel;

let location: LocationStub;
let storage: ReturnType<typeof spyOnLocalStorage>;

beforeEach(() => {
  location = stubLocation(`${APP_ORIGIN}/boards/7`);
  storage = spyOnLocalStorage();
  configureUsersApi({ baseUrl: APP_ORIGIN });
  (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = undefined;
});

afterEach(() => {
  storage.restore();
  location.restore();
  globalThis.fetch = originalFetch;
  (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = realBroadcastChannel;
  resetAll();
});

const SESSION_INFO = { session: tokenResponse().session, profile: PROFILE_A, profiles: [PROFILE_A] };

function routes(extra: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    'GET /v1/auth/host': () => REMOTE_DISCOVERY,
    'GET /v1/session': () => SESSION_INFO,
    'GET /v1/me': () => USER_VIEW,
    'POST /v1/session/logout': () => undefined,
    'POST /v1/auth/handoff': () => tokenResponse({ access_token: jwtFixture('child'), refresh_token: 'r-child' }),
    ...extra,
  };
}

function signedInTab(): void {
  setStoredToken(jwtFixture('child'));
  setStoredRefreshToken('refresh-1');
  setStoredProfileUuid(PROFILE_A.uuid);
}

interface Mounted {
  auth: () => AuthContextValue;
  navigations: string[];
}

function mount(children: React.ReactNode = null, props: Partial<React.ComponentProps<typeof AuthProvider>> = {}): Mounted {
  let latest: AuthContextValue | null = null;
  const navigations: string[] = [];
  function Capture() {
    latest = useAuth();
    return null;
  }
  render(
    <AuthProvider onNavigate={(p) => navigations.push(p)} {...props}>
      <Capture />
      {children}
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

describe('AuthProvider against a remote host', () => {
  test('a reload discovers the host first, hydrates the session at the host and the user at the app', async () => {
    signedInTab();
    const calls = mockFetch(routes());
    const m = mount();
    await waitFor(() => expect(m.auth().user).not.toBeNull());
    expect(ids(calls)).toEqual([
      `GET ${APP_ORIGIN}/v1/auth/host`,
      `GET ${HOST_ORIGIN}/v1/session`,
      `GET ${APP_ORIGIN}/v1/me`,
    ]);
    expect(m.auth().authHost?.mode).toBe('remote');
    expect(calls.every((c) => c.credentials === 'omit')).toBe(true);
    expect(storage.writes).toEqual([]);
  });

  test('a failed discovery keeps the tokens, exposes a retryable error and retries discovery', async () => {
    signedInTab();
    let attempt = 0;
    const calls = mockFetch(routes({ 'GET /v1/auth/host': () => (++attempt === 1 ? errorReply(503, 'unavailable') : REMOTE_DISCOVERY) }));
    const m = mount();
    await waitFor(() => expect(m.auth().sessionError?.status).toBe(503));
    expect(getStoredToken()).not.toBeNull();
    expect(getStoredRefreshToken()).toBe('refresh-1');
    expect(ids(calls)).toEqual([`GET ${APP_ORIGIN}/v1/auth/host`]);
    await act(async () => {
      await m.auth().retrySession();
    });
    await waitFor(() => expect(m.auth().user).not.toBeNull());
    expect(m.auth().sessionError).toBeNull();
    expect(ids(calls)).toContain(`GET ${HOST_ORIGIN}/v1/session`);
  });

  test('completeHandoff redeems at the host with the stored verifier even when it runs before hydration', async () => {
    setStoredHandoffVerifier('v'.repeat(43));
    const calls = mockFetch(routes());
    const m = mount();
    let response: unknown;
    await act(async () => {
      response = await m.auth().completeHandoff('code-1');
    });
    expect(response).toBeDefined();
    const handoff = calls.find((c) => c.path === '/v1/auth/handoff')!;
    expect(handoff.origin).toBe(HOST_ORIGIN);
    expect(handoff.credentials).toBe('omit');
    expect(handoff.body).toEqual({ code: 'code-1', verifier: 'v'.repeat(43) });
    expect(getStoredHandoffVerifier()).toBeNull();
    expect(getStoredToken()).not.toBeNull();
    expect(getStoredRefreshToken()).toBe('r-child');
    expect(location.assigned).toEqual([]);
  });

  test('a refused handoff still spends the verifier (the code is consumed)', async () => {
    setStoredHandoffVerifier('v'.repeat(43));
    mockFetch(routes({ 'POST /v1/auth/handoff': () => errorReply(401, 'users.handoff_invalid') }));
    const m = mount();
    await act(async () => {
      await m.auth().completeHandoff('code-1').catch(() => undefined);
    });
    expect(getStoredHandoffVerifier()).toBeNull();
  });

  test('logout ends only this app session at the host with the child token and clears the tab', async () => {
    signedInTab();
    const child = getStoredToken();
    const calls = mockFetch(routes());
    const m = mount();
    await waitFor(() => expect(m.auth().user).not.toBeNull());
    await act(async () => {
      await m.auth().logout();
    });
    const logout = calls.find((c) => c.path === '/v1/session/logout')!;
    expect(logout.origin).toBe(HOST_ORIGIN);
    expect(logout.credentials).toBe('omit');
    expect(logout.headers['Authorization']).toBe(`Bearer ${child}`);
    expect(getStoredToken()).toBeNull();
    expect(getStoredRefreshToken()).toBeNull();
    expect(getStoredProfileUuid()).toBeNull();
    expect(m.navigations).toEqual(['/auth/login']);
  });

  test('local logout goes to the app API', async () => {
    signedInTab();
    const calls = mockFetch(routes({ 'GET /v1/auth/host': () => ({ mode: 'local' }) }));
    const m = mount();
    await waitFor(() => expect(m.auth().user).not.toBeNull());
    await act(async () => {
      await m.auth().logout();
    });
    expect(calls.find((c) => c.path === '/v1/session/logout')!.origin).toBe(APP_ORIGIN);
    expect(calls.some((c) => c.origin === HOST_ORIGIN)).toBe(false);
  });
});

describe('signIn', () => {
  test('remote: navigates to the host authorize page and resumes at the given path', async () => {
    mockFetch(routes());
    const m = mount();
    await waitFor(() => expect(m.auth().isLoading).toBe(false));
    await act(async () => {
      await m.auth().signIn({ returnPath: '/boards/3' });
    });
    expect(location.assigned).toHaveLength(1);
    expect(location.assigned[0]!.startsWith(`${AUTHORIZE_URL}?`)).toBe(true);
    expect(sessionStorage.getItem('auth_token.signin_return')).toBe('/boards/3');
    expect(getStoredSignInState()).not.toBeNull();
    expect(m.navigations).toEqual([]);
  });

  test('local: navigates to the login path through onNavigate and starts nothing', async () => {
    mockFetch(routes({ 'GET /v1/auth/host': () => ({ mode: 'local' }) }));
    configureUsersApi({ unauthenticatedReturnParam: 'return' });
    const m = mount();
    await waitFor(() => expect(m.auth().isLoading).toBe(false));
    await act(async () => {
      await m.auth().signIn();
    });
    expect(m.navigations).toEqual(['/auth/login?return=%2Fboards%2F7']);
    expect(location.assigned).toEqual([]);
    expect(getStoredHandoffVerifier()).toBeNull();
  });
});

describe('RequireAuth in a client app', () => {
  function Protected() {
    return (
      <RequireAuth>
        <p>secret</p>
      </RequireAuth>
    );
  }

  test('a tab with no session and no sibling re-runs the remote sign-in', async () => {
    const calls = mockFetch(routes());
    mount(<Protected />);
    await waitFor(() => expect(location.assigned).toHaveLength(1));
    expect(location.assigned[0]!.startsWith(`${AUTHORIZE_URL}?`)).toBe(true);
    // No session call was made without a lineage to refresh.
    expect(ids(calls)).toEqual([`GET ${APP_ORIGIN}/v1/auth/host`]);
  });

  test('a start refused as a loop shows the notice and a manual Sign in that is not refused', async () => {
    mockFetch(routes());
    // This tab started a sign-in a moment ago and is back, still signed out.
    sessionStorage.setItem('auth_token.signin_attempt', String(Date.now()));
    mount(<Protected />);
    const alert = await screen.findByRole('alert');
    expect(alert.textContent).toContain('Signing in did not complete');
    expect(location.assigned).toEqual([]);
    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
    });
    await waitFor(() => expect(location.assigned).toHaveLength(1));
  });

  test('an explicit onUnauthenticated wins: no automatic sign-in', async () => {
    mockFetch(routes());
    const seen: string[] = [];
    mount(
      <RequireAuth onUnauthenticated={() => seen.push('called')}>
        <p>secret</p>
      </RequireAuth>,
    );
    await waitFor(() => expect(seen).toEqual(['called']));
    expect(location.assigned).toEqual([]);
  });

  test('a local deployment keeps the no-op default', async () => {
    mockFetch(routes({ 'GET /v1/auth/host': () => ({ mode: 'local' }) }));
    mount(<Protected />);
    await new Promise((r) => setTimeout(r, 30));
    expect(location.assigned).toEqual([]);
    expect(screen.queryByText('secret')).toBeNull();
  });
});
