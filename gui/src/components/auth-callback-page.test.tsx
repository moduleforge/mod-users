import { afterEach, beforeEach, describe, expect, test } from 'bun:test';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import { jwtFixture } from '../test-support/jwt';
import { AuthCallbackPage } from './auth-callback-page';
import { AuthProvider } from '../lib/auth-context';
import {
  configureUsersApi,
  getStoredHandoffVerifier,
  getStoredRefreshToken,
  getStoredSignInReturnPath,
  getStoredSignInState,
  getStoredToken,
  setStoredHandoffVerifier,
  setStoredSignIn,
} from '../lib/config';
import { PROFILE_A, PROFILE_B, tokenResponse, USER_VIEW } from '../test-support/users-fixtures';
import {
  APP_ORIGIN,
  HOST_ORIGIN,
  REMOTE_DISCOVERY,
  errorReply,
  mockFetch,
  resetAll,
  spyOnLocalStorage,
  type Handler,
  type RecordedCall,
} from '../test-support/remote-host';

const originalFetch = globalThis.fetch;
const realBroadcastChannel = (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel;
const realReplaceState = window.history.replaceState;

const VERIFIER = 'v'.repeat(43);
const STATE = 'state-1';

let storage: ReturnType<typeof spyOnLocalStorage>;
let events: string[];

beforeEach(() => {
  storage = spyOnLocalStorage();
  configureUsersApi({ baseUrl: APP_ORIGIN });
  (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = undefined;
  window.location.hash = '';
  events = [];
  // Records when the fragment is scrubbed so it can be ordered against fetches.
  window.history.replaceState = function (this: History, ...args: Parameters<History['replaceState']>) {
    events.push('scrub');
    return realReplaceState.apply(this, args);
  };
});

afterEach(() => {
  cleanup();
  window.history.replaceState = realReplaceState;
  storage.restore();
  globalThis.fetch = originalFetch;
  (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = realBroadcastChannel;
  window.location.hash = '';
  resetAll();
});

function routes(extra: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    'GET /v1/auth/host': () => REMOTE_DISCOVERY,
    'GET /v1/session': () => ({
      session: tokenResponse().session,
      profile: PROFILE_A,
      profiles: [PROFILE_A],
    }),
    'GET /v1/me': () => USER_VIEW,
    'POST /v1/auth/handoff': () => {
      events.push('handoff');
      return tokenResponse({ access_token: jwtFixture('child'), refresh_token: 'r-child' });
    },
    ...extra,
  };
}

function startSignIn(returnPath = '/boards/7'): void {
  setStoredHandoffVerifier(VERIFIER);
  setStoredSignIn(STATE, returnPath);
}

interface Outcome {
  completed: string[];
  errors: string[];
  selections: Array<[string, string]>;
}

function mount(props: { withSelectionHandler?: boolean } = {}): Outcome {
  const outcome: Outcome = { completed: [], errors: [], selections: [] };
  render(
    <AuthProvider>
      <AuthCallbackPage
        onComplete={(p) => outcome.completed.push(p)}
        onError={(m) => outcome.errors.push(m)}
        onSelectionRequired={
          props.withSelectionHandler
            ? (selectPath, returnPath) => outcome.selections.push([selectPath, returnPath])
            : undefined
        }
      />
    </AuthProvider>,
  );
  return outcome;
}

const handoffCalls = (calls: RecordedCall[]) => calls.filter((c) => c.path === '/v1/auth/handoff');

describe('AuthCallbackPage redemption', () => {
  test('redeems once at the host with the stored verifier, stores tokens in sessionStorage only, and completes at the stored return path', async () => {
    startSignIn('/boards/7?tab=2');
    window.location.hash = `#code=code-1&state=${STATE}`;
    const calls = mockFetch(routes());
    const outcome = mount();
    await waitFor(() => expect(outcome.completed).toEqual(['/boards/7?tab=2']));
    expect(handoffCalls(calls)).toHaveLength(1);
    const [call] = handoffCalls(calls);
    expect(call!.origin).toBe(HOST_ORIGIN);
    expect(call!.credentials).toBe('omit');
    expect(call!.body).toEqual({ code: 'code-1', verifier: VERIFIER });
    expect(getStoredToken()).toBe(jwtFixture('child'));
    expect(getStoredRefreshToken()).toBe('r-child');
    // Nothing reached a persistent store.
    expect(storage.writes).toEqual([]);
    expect(localStorage.length).toBe(0);
    // Verifier and pending sign-in are spent.
    expect(getStoredHandoffVerifier()).toBeNull();
    expect(getStoredSignInState()).toBeNull();
    expect(getStoredSignInReturnPath()).toBeNull();
    expect(outcome.errors).toEqual([]);
  });

  test('scrubs the fragment before the code is redeemed', async () => {
    startSignIn();
    window.location.hash = `#code=code-1&state=${STATE}`;
    mockFetch(routes());
    const outcome = mount();
    await waitFor(() => expect(outcome.completed).toHaveLength(1));
    expect(window.location.hash).toBe('');
    expect(events.indexOf('scrub')).toBeGreaterThanOrEqual(0);
    expect(events.indexOf('scrub')).toBeLessThan(events.indexOf('handoff'));
  });

  test('an unsafe stored return path falls back to the default', async () => {
    startSignIn('//evil.test');
    window.location.hash = `#code=code-1&state=${STATE}`;
    mockFetch(routes());
    const outcome = mount();
    await waitFor(() => expect(outcome.completed).toEqual(['/']));
  });

  test('selection_required goes to the selection handler with the stored return path', async () => {
    startSignIn('/dash');
    window.location.hash = `#code=code-1&state=${STATE}`;
    mockFetch(
      routes({
        'POST /v1/auth/handoff': () =>
          tokenResponse({
            access_token: null,
            selection_required: true,
            profile: null,
            profiles: [PROFILE_A, PROFILE_B],
          }),
      }),
    );
    const outcome = mount({ withSelectionHandler: true });
    await waitFor(() => expect(outcome.selections).toEqual([['/auth/select-profile', '/dash']]));
    expect(outcome.completed).toEqual([]);
  });
});

describe('AuthCallbackPage refusals', () => {
  test('a state mismatch is refused without redeeming, clears the verifier, and stores no token', async () => {
    startSignIn();
    window.location.hash = '#code=code-1&state=forged';
    const calls = mockFetch(routes());
    const outcome = mount();
    await waitFor(() => expect(outcome.errors).toHaveLength(1));
    expect(handoffCalls(calls)).toHaveLength(0);
    expect(getStoredHandoffVerifier()).toBeNull();
    expect(getStoredSignInState()).toBeNull();
    expect(getStoredToken()).toBeNull();
    expect(outcome.completed).toEqual([]);
    expect(window.location.hash).toBe('');
    await screen.findByText(/could not be verified/);
  });

  test('a callback with no stored state (a sign-in this tab did not start) is refused', async () => {
    setStoredHandoffVerifier(VERIFIER);
    window.location.hash = `#code=code-1&state=${STATE}`;
    const calls = mockFetch(routes());
    const outcome = mount();
    await waitFor(() => expect(outcome.errors).toHaveLength(1));
    expect(handoffCalls(calls)).toHaveLength(0);
    expect(getStoredHandoffVerifier()).toBeNull();
    expect(getStoredToken()).toBeNull();
  });

  test('a missing state in the fragment is refused', async () => {
    startSignIn();
    window.location.hash = '#code=code-1';
    const calls = mockFetch(routes());
    const outcome = mount();
    await waitFor(() => expect(outcome.errors).toHaveLength(1));
    expect(handoffCalls(calls)).toHaveLength(0);
    expect(getStoredHandoffVerifier()).toBeNull();
  });

  test('a matching state with no code is refused and clears the pending sign-in', async () => {
    startSignIn();
    window.location.hash = `#state=${STATE}`;
    const calls = mockFetch(routes());
    const outcome = mount();
    await waitFor(() => expect(outcome.errors).toHaveLength(1));
    expect(handoffCalls(calls)).toHaveLength(0);
    expect(getStoredHandoffVerifier()).toBeNull();
    expect(getStoredSignInState()).toBeNull();
  });

  test('a refused redemption reports an error and spends the verifier and state', async () => {
    startSignIn();
    window.location.hash = `#code=code-1&state=${STATE}`;
    const calls = mockFetch(
      routes({ 'POST /v1/auth/handoff': () => errorReply(401, 'users.handoff_invalid') }),
    );
    const outcome = mount();
    await waitFor(() => expect(outcome.errors).toHaveLength(1));
    expect(handoffCalls(calls)).toHaveLength(1);
    expect(getStoredHandoffVerifier()).toBeNull();
    expect(getStoredSignInState()).toBeNull();
    expect(getStoredToken()).toBeNull();
    expect(outcome.completed).toEqual([]);
  });

  test('a matching state without this tab\'s verifier reports the same-tab message and sends no request', async () => {
    setStoredSignIn(STATE, '/boards/7');
    window.location.hash = `#code=code-1&state=${STATE}`;
    const calls = mockFetch(routes());
    const outcome = mount();
    await waitFor(() => expect(outcome.errors).toHaveLength(1));
    expect(outcome.errors[0]).toMatch(/same browser tab/);
    expect(handoffCalls(calls)).toHaveLength(0);
  });
});

describe('AuthCallbackPage reload', () => {
  test('loading the page again after a redemption does nothing harmful', async () => {
    startSignIn();
    window.location.hash = `#code=code-1&state=${STATE}`;
    const calls = mockFetch(routes());
    const first = mount();
    await waitFor(() => expect(first.completed).toHaveLength(1));
    cleanup();

    // The same URL, reloaded: the fragment is gone and the session stays.
    const second = mount();
    await waitFor(() => expect(second.completed).toEqual(['/']));
    expect(handoffCalls(calls)).toHaveLength(1);
    expect(second.errors).toEqual([]);
    expect(getStoredToken()).toBe(jwtFixture('child'));
  });

  test('the same fragment replayed after a redemption is refused and leaves the session intact', async () => {
    startSignIn();
    window.location.hash = `#code=code-1&state=${STATE}`;
    const calls = mockFetch(routes());
    const first = mount();
    await waitFor(() => expect(first.completed).toHaveLength(1));
    cleanup();

    window.location.hash = `#code=code-1&state=${STATE}`;
    const second = mount();
    await waitFor(() => expect(second.errors).toHaveLength(1));
    expect(handoffCalls(calls)).toHaveLength(1);
    expect(getStoredToken()).toBe(jwtFixture('child'));
  });

  test('opened directly in a tab with no session reports an error', async () => {
    const calls = mockFetch(routes());
    const outcome = mount();
    await waitFor(() => expect(outcome.errors).toHaveLength(1));
    expect(handoffCalls(calls)).toHaveLength(0);
    expect(outcome.completed).toEqual([]);
  });
});
