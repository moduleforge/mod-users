import { afterEach, beforeEach, describe, expect, test } from 'bun:test';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { jwtFixture } from '../test-support/jwt';
import { FakeBroadcastChannel } from '../test-support/fake-broadcast-channel';
import { AuthorizePage } from './authorize-page';
import { AuthProvider } from '../lib/auth-context';
import { startForkResponder } from '../lib/fork';
import {
  configureUsersApi,
  getStoredToken,
  setStoredProfileUuid,
  setStoredRefreshToken,
  setStoredToken,
} from '../lib/config';
import { setStepUpHandler } from '../lib/api';
import { PROFILE_A, PROFILE_B, tokenResponse, USER_VIEW } from '../test-support/users-fixtures';
import {
  HOST_ORIGIN,
  errorReply,
  jsonResponse,
  mockFetch,
  resetAll,
  stubLocation,
  type Handler,
  type LocationStub,
  type RecordedCall,
} from '../test-support/remote-host';

const originalFetch = globalThis.fetch;
const realBroadcastChannel = (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel;

let location: LocationStub;

beforeEach(() => {
  location = stubLocation(`${HOST_ORIGIN}/auth/authorize`);
  configureUsersApi({ baseUrl: HOST_ORIGIN });
  (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = undefined;
  FakeBroadcastChannel.reset();
});

afterEach(() => {
  cleanup();
  setStepUpHandler(null);
  location.restore();
  globalThis.fetch = originalFetch;
  (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = realBroadcastChannel;
  resetAll();
});

const CHALLENGE = 'c'.repeat(43);
const QUERY = {
  client_id: 'app-todo',
  code_challenge: CHALLENGE,
  code_challenge_method: 'S256',
  state: 'state-1',
};
const REDIRECT = 'https://app.test/auth/callback#code=one-time&state=state-1';
const SESSION_INFO = { session: tokenResponse().session, profile: PROFILE_A, profiles: [PROFILE_A] };
const CONFIRMATION = {
  confirmation_required: true,
  account: { email: 'ada@example.test', profile: null },
  client_app: { client_id: 'app-todo', name: 'Todo App' },
};

function routes(extra: Record<string, Handler> = {}): Record<string, Handler> {
  return {
    'GET /v1/auth/host': () => ({ mode: 'local' }),
    'GET /v1/session': () => SESSION_INFO,
    'GET /v1/me': () => USER_VIEW,
    'POST /v1/session/authorize': () => ({ redirect_url: REDIRECT }),
    ...extra,
  };
}

function signedInTab(): void {
  setStoredToken(jwtFixture('host-access'));
  setStoredRefreshToken('host-refresh');
  setStoredProfileUuid(PROFILE_A.uuid);
}

function mount(query: Parameters<typeof AuthorizePage>[0]['query'] = QUERY, onCancel?: () => void) {
  render(
    <AuthProvider>
      <AuthorizePage query={query} onCancel={onCancel} />
    </AuthProvider>,
  );
}

const authorizeCalls = (calls: RecordedCall[]) =>
  calls.filter((c) => c.path === '/v1/session/authorize');

describe('AuthorizePage input validation', () => {
  const invalid: Array<[string, Record<string, string | undefined>]> = [
    ['a missing client_id', { ...QUERY, client_id: undefined }],
    ['a client_id with a path', { ...QUERY, client_id: '../x' }],
    ['a missing code_challenge', { ...QUERY, code_challenge: undefined }],
    ['a code_challenge of the wrong length', { ...QUERY, code_challenge: 'short' }],
    ['a plain code_challenge_method', { ...QUERY, code_challenge_method: 'plain' }],
    ['a missing state', { ...QUERY, state: undefined }],
    ['a state with unsafe characters', { ...QUERY, state: 'a b<' }],
  ];
  for (const [name, query] of invalid) {
    test(`${name} is refused before any authorize call`, async () => {
      signedInTab();
      const calls = mockFetch(routes());
      mount(query);
      await screen.findByText(/sign-in link is not valid/i);
      expect(authorizeCalls(calls)).toHaveLength(0);
      expect(location.assigned).toEqual([]);
    });
  }
});

describe('AuthorizePage token sources', () => {
  test('the tab token is sent as the bearer, same-origin, and the tab navigates to the answered redirect_url', async () => {
    signedInTab();
    const calls = mockFetch(routes());
    mount();
    await waitFor(() => expect(location.assigned).toEqual([REDIRECT]));
    const [call] = authorizeCalls(calls);
    expect(authorizeCalls(calls)).toHaveLength(1);
    expect(call!.origin).toBe(HOST_ORIGIN);
    expect(call!.credentials).toBe('same-origin');
    expect(call!.headers['Content-Type']).toBe('application/json');
    expect(call!.headers['Authorization']).toBe(`Bearer ${getStoredToken()}`);
    expect(call!.body).toEqual({
      client_id: 'app-todo',
      code_challenge: CHALLENGE,
      code_challenge_method: 'S256',
      state: 'state-1',
    });
  });

  test('a tab with no token takes one from a sibling tab through the fork before authorizing', async () => {
    (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = FakeBroadcastChannel;
    const stop = startForkResponder(() => jwtFixture('sibling'));
    const calls = mockFetch(
      routes({ 'POST /v1/session/fork': () => tokenResponse() }),
    );
    mount();
    await waitFor(() => expect(location.assigned).toEqual([REDIRECT]));
    stop();
    const order = calls.map((c) => `${c.method} ${c.path}`);
    expect(order.indexOf('POST /v1/session/fork')).toBeGreaterThanOrEqual(0);
    expect(order.indexOf('POST /v1/session/fork')).toBeLessThan(
      order.indexOf('POST /v1/session/authorize'),
    );
    expect(authorizeCalls(calls)[0]!.headers['Authorization']).toBe(
      `Bearer ${jwtFixture('access-1')}`,
    );
  });

  test('with no token and no sibling the cookie path sends no bearer, confirms, and re-posts with confirm after consent', async () => {
    let n = 0;
    const calls = mockFetch(
      routes({
        'POST /v1/session/authorize': () => (n++ === 0 ? CONFIRMATION : { redirect_url: REDIRECT }),
      }),
    );
    mount();
    await screen.findByText('ada@example.test');
    expect(screen.getByText('Todo App')).toBeTruthy();
    const [first] = authorizeCalls(calls);
    expect(first!.credentials).toBe('same-origin');
    expect(first!.headers['Authorization']).toBeUndefined();
    expect(first!.headers['Content-Type']).toBe('application/json');
    expect(first!.body).not.toHaveProperty('confirm');
    // No prompt answer yet: nothing was sent to the client app.
    expect(location.assigned).toEqual([]);

    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
    await waitFor(() => expect(location.assigned).toEqual([REDIRECT]));
    const sent = authorizeCalls(calls);
    expect(sent).toHaveLength(2);
    expect(sent[1]!.credentials).toBe('same-origin');
    expect(sent[1]!.headers['Authorization']).toBeUndefined();
    expect(sent[1]!.body).toEqual({ ...(sent[0]!.body as object), confirm: true });
  });

  test('the confirmation names the account and the profile the client session will act as', async () => {
    mockFetch(
      routes({
        'POST /v1/session/authorize': () => ({
          ...CONFIRMATION,
          account: { email: 'ada@example.test', profile: PROFILE_B },
        }),
      }),
    );
    mount();
    await screen.findByText('ada@example.test');
    expect(screen.getByText(PROFILE_B.display_name)).toBeTruthy();
    const prompt = screen.getByText('ada@example.test').closest('p')!;
    expect(prompt.textContent).toBe(
      `Continue as ada@example.test (${PROFILE_B.display_name}) to Todo App?`,
    );
  });

  test('an account with no email is named by its profile alone', async () => {
    mockFetch(
      routes({
        'POST /v1/session/authorize': () => ({
          ...CONFIRMATION,
          account: { email: null, profile: PROFILE_B },
        }),
      }),
    );
    mount();
    const name = await screen.findByText(PROFILE_B.display_name);
    expect(name.closest('p')!.textContent).toBe(`Continue as ${PROFILE_B.display_name} to Todo App?`);
  });

  test('declining the confirmation sends nothing to the client and does not re-post', async () => {
    const calls = mockFetch(routes({ 'POST /v1/session/authorize': () => CONFIRMATION }));
    let cancelled = 0;
    mount(QUERY, () => (cancelled += 1));
    fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }));
    await screen.findByText(/cancelled/i);
    expect(cancelled).toBe(1);
    expect(authorizeCalls(calls)).toHaveLength(1);
    expect(location.assigned).toEqual([]);
  });

  test('a second confirmation request after confirm is an error, not a loop', async () => {
    const calls = mockFetch(routes({ 'POST /v1/session/authorize': () => CONFIRMATION }));
    mount();
    fireEvent.click(await screen.findByRole('button', { name: 'Continue' }));
    await screen.findByText(/something went wrong/i);
    expect(authorizeCalls(calls)).toHaveLength(2);
    expect(location.assigned).toEqual([]);
  });

  test('a 401 shows the login form; signing in authorizes again with the new token', async () => {
    let n = 0;
    const calls = mockFetch(
      routes({
        'POST /v1/session/authorize': () =>
          n++ === 0 ? errorReply(401, 'unauthenticated') : { redirect_url: REDIRECT },
        'POST /v1/auth/login': () => tokenResponse(),
      }),
    );
    mount();
    fireEvent.change(await screen.findByLabelText('Email'), {
      target: { value: 'ada@example.test' },
    });
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'pw' } });
    fireEvent.click(screen.getByRole('button', { name: /^sign in$/i }));
    await waitFor(() => expect(location.assigned).toEqual([REDIRECT]));
    const login = calls.find((c) => c.path === '/v1/auth/login')!;
    expect(login.credentials).toBe('same-origin');
    expect(login.headers['Content-Type']).toBe('application/json');
    const sent = authorizeCalls(calls);
    expect(sent).toHaveLength(2);
    expect(sent[1]!.headers['Authorization']).toBe(`Bearer ${jwtFixture('access-1')}`);
  });
});

describe('AuthorizePage navigation', () => {
  test('navigates only to the redirect_url the host answers, never to a URL in the query', async () => {
    signedInTab();
    mockFetch(routes());
    mount({ ...QUERY, redirect_url: 'https://evil.test/', redirect_uri: 'https://evil.test/' } as never);
    await waitFor(() => expect(location.assigned).toEqual([REDIRECT]));
    expect(location.hrefs).toEqual([]);
  });

  test('refuses a redirect_url that is not a web URL', async () => {
    signedInTab();
    mockFetch(routes({ 'POST /v1/session/authorize': () => ({ redirect_url: 'javascript:alert(1)' }) }));
    mount();
    await screen.findByText(/something went wrong/i);
    expect(location.assigned).toEqual([]);
  });

  test('refuses an answer with no redirect_url and no confirmation', async () => {
    signedInTab();
    mockFetch(routes({ 'POST /v1/session/authorize': () => ({}) }));
    mount();
    await screen.findByText(/something went wrong/i);
    expect(location.assigned).toEqual([]);
  });
});

describe('AuthorizePage errors', () => {
  const detail = (status: number, code: string, detailCode: string): Response =>
    jsonResponse(
      { error: { code, message: 'server text', details: [{ field: '', code: detailCode, message: 'x' }] } },
      status,
    );

  const cases: Array<[string, () => Response, RegExp]> = [
    [
      'users.app_login_not_granted',
      () => detail(403, 'forbidden', 'users.app_login_not_granted'),
      /has not been granted access to this application/,
    ],
    [
      'users.client_not_registered',
      () => detail(403, 'forbidden', 'users.client_not_registered'),
      /not set up to sign in here/,
    ],
    [
      'users.delegation_not_allowed',
      () => detail(403, 'forbidden', 'users.delegation_not_allowed'),
      /cannot be used to sign in to another application/,
    ],
    ['a bare 403', () => errorReply(403, 'forbidden'), /request was refused/],
    ['a 400', () => errorReply(400, 'invalid_input'), /sign-in link is not valid/],
  ];
  for (const [name, reply, copy] of cases) {
    test(`${name} renders on the host and never navigates`, async () => {
      signedInTab();
      const calls = mockFetch(routes({ 'POST /v1/session/authorize': reply }));
      mount();
      await screen.findByText(copy);
      expect(location.assigned).toEqual([]);
      expect(authorizeCalls(calls)).toHaveLength(1);
      expect(screen.queryByLabelText('Email')).toBeNull();
    });
  }

  test('a step-up action prompts through StepUpDialog and the authorize call is retried once', async () => {
    signedInTab();
    let unlocked = false;
    const calls = mockFetch(
      routes({
        'POST /v1/session/authorize': () =>
          unlocked
            ? { redirect_url: REDIRECT }
            : jsonResponse(
                { action: { code: 'users.step_up_required', message: 'Confirm.', path: '/step-up' } },
                409,
              ),
        'POST /v1/session/step-up/password': () => {
          unlocked = true;
          return tokenResponse({ access_token: jwtFixture('stepped'), refresh_token: null });
        },
      }),
    );
    mount();
    fireEvent.click(await screen.findByRole('button', { name: 'Use my password' }));
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'pw' } });
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }));
    await waitFor(() => expect(location.assigned).toEqual([REDIRECT]));
    expect(authorizeCalls(calls)).toHaveLength(2);
    expect(authorizeCalls(calls)[1]!.headers['Authorization']).toBe(
      `Bearer ${jwtFixture('stepped')}`,
    );
  });
  test('an OIDC step-up started here returns to the same path with its query, which reaches the confirmation step', async () => {
    signedInTab();
    const query = new URLSearchParams(QUERY).toString();
    const here = `/auth/authorize?${query}`;
    location.restore();
    location = stubLocation(`${HOST_ORIGIN}${here}`);
    const PROVIDER_URL = 'https://idp.test/authorize?state=x';
    const calls = mockFetch(
      routes({
        'GET /v1/auth/providers': () => [{ id: 'google', display_name: 'Google' }],
        'POST /v1/session/authorize': () =>
          jsonResponse(
            { action: { code: 'users.step_up_required', message: 'Confirm.', path: '/step-up' } },
            409,
          ),
        [`POST /v1/session/step-up/oidc/google/start?return=${encodeURIComponent(here)}`]: () => ({
          authorize_url: PROVIDER_URL,
        }),
      }),
    );
    mount();
    fireEvent.click(await screen.findByRole('button', { name: 'Continue with Google' }));
    await waitFor(() => expect(location.assigned).toEqual([PROVIDER_URL]));
    const start = calls.find((c) => c.path.includes('/step-up/oidc/google/start'))!;
    expect(new URL(start.url).searchParams.get('return')).toBe(here);

    // The provider round trip lands back on the same path and query.
    cleanup();
    location.restore();
    location = stubLocation(`${HOST_ORIGIN}${here}`);
    mockFetch(routes({ 'POST /v1/session/authorize': () => CONFIRMATION }));
    mount(Object.fromEntries(new URLSearchParams(window.location.search)) as typeof QUERY);
    await screen.findByRole('button', { name: 'Continue' });
    expect(screen.queryByText(/something went wrong/i)).toBeNull();
  });
});
