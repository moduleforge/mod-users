import { afterEach, beforeEach, describe, expect, test } from 'bun:test';
import { jwtFixture } from '../test-support/jwt';
import { ApiRequestError, createUsersClient, subscribeSessionEvents, type SessionEvent } from './api';
import { discoverAuthHost } from './auth-host';
import {
  configureUsersApi,
  getStoredHandoffVerifier,
  getStoredProfileUuid,
  getStoredRefreshToken,
  getStoredSignInReturnPath,
  getStoredSignInState,
  getStoredToken,
  setStoredProfileUuid,
  setStoredRefreshToken,
  setStoredToken,
} from './config';
import { forkFromSibling, startForkResponder } from './fork';
import { FakeBroadcastChannel } from '../test-support/fake-broadcast-channel';
import { PROFILE_A, tokenResponse } from '../test-support/users-fixtures';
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
const client = createUsersClient({ baseUrl: () => 'x' });

let location: LocationStub;
let storage: ReturnType<typeof spyOnLocalStorage>;
let events: SessionEvent[];
let unsubscribe: () => void;

const OK_SESSION = { session: tokenResponse().session, profile: PROFILE_A, profiles: [PROFILE_A] };
const TOKENS = tokenResponse({ access_token: jwtFixture('fresh'), refresh_token: 'rotated' });

/** Replies for every route a test may hit, so only routing is under test. */
const ROUTES: Record<string, Handler> = {
  'GET /v1/auth/host': () => ({ mode: 'local' }),
  'GET /v1/session': () => OK_SESSION,
  'POST /v1/session/switch': () => TOKENS,
  'POST /v1/session/fork': () => TOKENS,
  'POST /v1/session/step-up/password': () => TOKENS,
  'POST /v1/session/step-up/email-code/request': () => undefined,
  'POST /v1/session/step-up/email-code/verify': () => TOKENS,
  'POST /v1/session/logout': () => undefined,
  'POST /v1/session/authorize': () => ({ redirect_url: 'https://c.test/auth/callback#code=c&state=s' }),
  'POST /v1/auth/token': () => TOKENS,
  'POST /v1/auth/handoff': () => TOKENS,
  'POST /v1/auth/login': () => TOKENS,
  'POST /v1/auth/register': () => TOKENS,
  'POST /v1/auth/anonymous': () => TOKENS,
  'POST /v1/auth/email-code/verify': () => TOKENS,
  'POST /v1/auth/email-code/request': () => undefined,
  'POST /v1/bootstrap': () => TOKENS,
  'GET /v1/me': () => ({ uuid: 'u' }),
  'PUT /v1/me': () => ({ uuid: 'u' }),
  'GET /v1/audit': () => ({ entries: [], total: 0 }),
};

function signedInTab(): void {
  setStoredToken(jwtFixture('child'));
  setStoredRefreshToken('refresh-1');
  setStoredProfileUuid(PROFILE_A.uuid);
}

beforeEach(() => {
  location = stubLocation(`${APP_ORIGIN}/boards/7?tab=a`);
  storage = spyOnLocalStorage();
  events = [];
  unsubscribe = subscribeSessionEvents((e) => events.push(e));
  configureUsersApi({ baseUrl: APP_ORIGIN });
  (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = undefined;
});

afterEach(() => {
  unsubscribe();
  storage.restore();
  location.restore();
  globalThis.fetch = originalFetch;
  (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = realBroadcastChannel;
  FakeBroadcastChannel.reset();
  resetAll();
});

async function useRemote(): Promise<RecordedCall[]> {
  const calls = mockFetch({ ...ROUTES, 'GET /v1/auth/host': () => REMOTE_DISCOVERY });
  await discoverAuthHost();
  calls.length = 0;
  return calls;
}

function useLocal(): RecordedCall[] {
  return mockFetch(ROUTES);
}

/** Every call the library makes, by name, with the origin it must reach in remote mode. */
const CALLS: Array<[string, (c: typeof client) => Promise<unknown>, 'host' | 'app']> = [
  ['auth.token (refresh grant)', (c) => c.auth.token({ grant_type: 'refresh_token', refresh_token: 'r', profile_uuid: PROFILE_A.uuid }), 'host'],
  ['auth.handoff', (c) => c.auth.handoff('code', 'verifier'), 'host'],
  ['session.get', (c) => c.session.get(), 'host'],
  ['session.switch', (c) => c.session.switch(PROFILE_A.uuid), 'host'],
  ['session.fork', (c) => c.session.fork({ accessToken: jwtFixture('sibling') }), 'host'],
  ['session.stepUp.password', (c) => c.session.stepUp.password('pw'), 'host'],
  ['session.stepUp.requestEmailCode', (c) => c.session.stepUp.requestEmailCode(), 'host'],
  ['session.stepUp.verifyEmailCode', (c) => c.session.stepUp.verifyEmailCode('123456'), 'host'],
  ['session.logout', (c) => c.session.logout(), 'host'],
  ['me.get', (c) => c.me.get(), 'app'],
  ['me.update', (c) => c.me.update({ given_name: 'A' }), 'app'],
  ['audit.list', (c) => c.audit.list(), 'app'],
  ['session.authorize', (c) => c.session.authorize({ client_id: 'a', code_challenge: 'c'.repeat(43), code_challenge_method: 'S256', state: 's' }), 'app'],
];

describe('call routing', () => {
  const appClient = createUsersClient({ baseUrl: APP_ORIGIN });

  test.each(CALLS)('remote mode: %s goes to the %s API with credentials omitted unless a host GUI call', async (name, run, target) => {
    signedInTab();
    const calls = await useRemote();
    await run(appClient);
    expect(calls).toHaveLength(1);
    expect(calls[0]!.origin).toBe(target === 'host' ? HOST_ORIGIN : APP_ORIGIN);
    // A client app's calls to the host never carry credentials; authorize is
    // the host GUI's own same-origin call and never leaves the page's API.
    expect(calls[0]!.credentials).toBe(name === 'session.authorize' ? 'same-origin' : 'omit');
  });

  test.each(CALLS)('local mode: %s stays on the app API', async (_name, run) => {
    signedInTab();
    const calls = useLocal();
    await run(appClient);
    expect(calls).toHaveLength(1);
    expect(calls[0]!.origin).toBe(APP_ORIGIN);
  });

  test('the bearer sent to the host is the tab child token', async () => {
    signedInTab();
    const calls = await useRemote();
    await appClient.session.get();
    expect(calls[0]!.headers['Authorization']).toBe(`Bearer ${getStoredToken()}`);
  });

  test('a call before discovery stays on the app API (the host is not yet known)', async () => {
    signedInTab();
    const calls = useLocal();
    await appClient.session.get();
    expect(calls[0]!.origin).toBe(APP_ORIGIN);
  });

  test('a configured authHostUrl routes without discovery', async () => {
    signedInTab();
    configureUsersApi({ authHostUrl: HOST_ORIGIN });
    const calls = useLocal();
    await appClient.session.get();
    expect(calls[0]!.origin).toBe(HOST_ORIGIN);
  });

  test('an expired access token refreshes at the host and replays on the app API', async () => {
    signedInTab();
    let meCalls = 0;
    const calls = mockFetch({
      ...ROUTES,
      'GET /v1/auth/host': () => REMOTE_DISCOVERY,
      'GET /v1/me': () => (++meCalls === 1 ? errorReply(401, 'unauthenticated') : { uuid: 'u' }),
    });
    await discoverAuthHost();
    calls.length = 0;
    await appClient.me.get();
    expect(calls.map((c) => `${c.method} ${c.origin}${c.path}`)).toEqual([
      `GET ${APP_ORIGIN}/v1/me`,
      `POST ${HOST_ORIGIN}/v1/auth/token`,
      `GET ${APP_ORIGIN}/v1/me`,
    ]);
    expect(calls.every((c) => c.credentials === 'omit')).toBe(true);
    expect(getStoredRefreshToken()).toBe('rotated');
  });

  test('the fork request (POST {host}/v1/session/fork) goes to the host with the sibling token', async () => {
    (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = FakeBroadcastChannel;
    const sibling = jwtFixture('sibling');
    const stop = startForkResponder(() => sibling);
    const calls = await useRemote();
    const forked = await forkFromSibling({ client: appClient, timeoutMs: 500 });
    stop();
    expect(forked).toBe(true);
    expect(calls).toHaveLength(1);
    expect(calls[0]!.method).toBe('POST');
    expect(calls[0]!.origin + calls[0]!.path).toBe(`${HOST_ORIGIN}/v1/session/fork`);
    expect(calls[0]!.headers['Authorization']).toBe(`Bearer ${sibling}`);
    expect(calls[0]!.credentials).toBe('omit');
  });

  test('no sibling answers: the tab stays signed out and sends no fork request', async () => {
    (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = FakeBroadcastChannel;
    const calls = await useRemote();
    expect(await forkFromSibling({ client: appClient, timeoutMs: 20 })).toBe(false);
    expect(calls).toEqual([]);
  });

  test('no token is ever written to localStorage', async () => {
    signedInTab();
    await useRemote();
    await appClient.auth.handoff('code', 'verifier');
    await appClient.session.get();
    expect(storage.writes).toEqual([]);
    expect(localStorage.length).toBe(0);
  });
});

describe('credentials of the host GUI auth calls', () => {
  const sameOriginClient = createUsersClient({ baseUrl: APP_ORIGIN });
  const SAME_ORIGIN: Array<[string, (c: typeof client) => Promise<unknown>]> = [
    ['auth.login', (c) => c.auth.login('a@b.c', 'pw')],
    ['auth.register', (c) => c.auth.register({ email: 'a@b.c', password: 'pw', given_name: 'A', family_name: 'B' })],
    ['auth.verifyEmailCode', (c) => c.auth.verifyEmailCode({ email: 'a@b.c', code: '123456' })],
    ['auth.anonymous', (c) => c.auth.anonymous({ device_id: 'd' })],
    ['auth.handoff', (c) => c.auth.handoff('code', 'verifier')],
    ['bootstrap.bootstrap', (c) => c.bootstrap.bootstrap({ operator: { kind: 'natural_person' }, admin: { email: 'a@b.c', password: 'pw', given_name: 'A', family_name: 'B' } }, 'setup')],
    ['session.authorize', (c) => c.session.authorize({ client_id: 'a', code_challenge: 'c'.repeat(43), code_challenge_method: 'S256', state: 's' })],
    ['session.logout', (c) => c.session.logout()],
  ];
  const OMIT: Array<[string, (c: typeof client) => Promise<unknown>]> = [
    ['auth.requestEmailCode', (c) => c.auth.requestEmailCode({ email: 'a@b.c' })],
    ['auth.token', (c) => c.auth.token({ grant_type: 'refresh_token', refresh_token: 'r', profile_uuid: PROFILE_A.uuid })],
    ['session.get', (c) => c.session.get()],
    ['session.switch', (c) => c.session.switch(PROFILE_A.uuid)],
    ['session.fork', (c) => c.session.fork({ accessToken: jwtFixture('sibling') })],
    ['session.stepUp.password', (c) => c.session.stepUp.password('pw')],
    ['session.stepUp.verifyEmailCode', (c) => c.session.stepUp.verifyEmailCode('123456')],
    ['me.get', (c) => c.me.get()],
  ];

  test.each(SAME_ORIGIN)('local mode: %s sends same-origin credentials and application/json', async (_n, run) => {
    signedInTab();
    const calls = useLocal();
    await run(sameOriginClient);
    expect(calls).toHaveLength(1);
    expect(calls[0]!.credentials).toBe('same-origin');
    expect(calls[0]!.headers['Content-Type']).toBe('application/json');
  });

  test('remote mode: a handoff routed to the host omits credentials', async () => {
    signedInTab();
    const calls = await useRemote();
    await sameOriginClient.auth.handoff('code', 'verifier');
    expect(calls).toHaveLength(1);
    expect(calls[0]!.origin).toBe(HOST_ORIGIN);
    expect(calls[0]!.credentials).toBe('omit');
  });

  test.each(OMIT)('local mode: %s omits credentials', async (_n, run) => {
    signedInTab();
    const calls = useLocal();
    await run(sameOriginClient);
    expect(calls[0]!.credentials).toBe('omit');
  });

  test('a relative base URL is the page origin, so the option applies', async () => {
    const calls = useLocal();
    await createUsersClient({ baseUrl: '' }).auth.login('a@b.c', 'pw');
    expect(calls[0]!.credentials).toBe('same-origin');
  });

  test('a base URL on another origin gets no credentials', async () => {
    const calls = useLocal();
    await createUsersClient({ baseUrl: 'https://api.other.test' }).auth.login('a@b.c', 'pw');
    expect(calls[0]!.origin).toBe('https://api.other.test');
    expect(calls[0]!.credentials).toBe('omit');
  });

  test('the option never sends include', async () => {
    const calls = useLocal();
    await Promise.all(SAME_ORIGIN.map(([, run]) => run(sameOriginClient)));
    expect(calls.every((c) => c.credentials !== 'include')).toBe(true);
  });

  test('remote mode: the app logout carries no credentials, only the child bearer', async () => {
    signedInTab();
    const calls = await useRemote();
    await sameOriginClient.session.logout();
    expect(calls[0]!.origin + calls[0]!.path).toBe(`${HOST_ORIGIN}/v1/session/logout`);
    expect(calls[0]!.credentials).toBe('omit');
    expect(calls[0]!.headers['Authorization']).toBe(`Bearer ${getStoredToken()}`);
  });

  test('authorize without a token sends no bearer, posts the body, and does not sign the tab out on 401', async () => {
    mockFetch({
      ...ROUTES,
      'POST /v1/session/authorize': () => errorReply(401, 'unauthenticated'),
    });
    const err = (await sameOriginClient.session
      .authorize({ client_id: 'a', code_challenge: 'c'.repeat(43), code_challenge_method: 'S256', state: 's', confirm: true })
      .catch((e: unknown) => e)) as ApiRequestError;
    expect(err.status).toBe(401);
    expect(location.hrefs).toEqual([]);
    expect(events.filter((e) => e.type === 'signed_out')).toEqual([]);
  });

  test('authorize carries the bearer when the tab holds one and answers the confirmation shape', async () => {
    signedInTab();
    const confirmation = {
      confirmation_required: true as const,
      account: { email: 'a@b.c', profile: null },
      client_app: { client_id: 'app-todo', name: 'Todo' },
    };
    const calls = mockFetch({ ...ROUTES, 'POST /v1/session/authorize': () => confirmation });
    const answer = await sameOriginClient.session.authorize({
      client_id: 'app-todo',
      code_challenge: 'c'.repeat(43),
      code_challenge_method: 'S256',
      state: 's',
    });
    expect(answer).toEqual(confirmation);
    expect(calls[0]!.headers['Authorization']).toBe(`Bearer ${getStoredToken()}`);
    expect(calls[0]!.body).toEqual({
      client_id: 'app-todo',
      code_challenge: 'c'.repeat(43),
      code_challenge_method: 'S256',
      state: 's',
    });
  });
});

describe('OIDC start calls in remote mode', () => {
  test('step-up and link starts are refused with a clear error and send nothing', async () => {
    signedInTab();
    const calls = await useRemote();
    const c = createUsersClient({ baseUrl: APP_ORIGIN });
    for (const start of [
      () => c.session.stepUp.startOidc('google'),
      () => c.me.credentials.startOidcLink('google'),
    ]) {
      const err = (await start().catch((e: unknown) => e)) as ApiRequestError;
      expect(err).toBeInstanceOf(ApiRequestError);
      expect(err.code).toBe('users.oidc_unsupported_remote');
    }
    expect(calls).toEqual([]);
  });

  test('local mode keeps include on both starts', async () => {
    signedInTab();
    const calls = mockFetch({
      ...ROUTES,
      'POST /v1/session/step-up/oidc/google/start': () => ({ authorize_url: 'https://idp.test/a' }),
      'POST /v1/me/credentials/oidc/google/start': () => ({ authorize_url: 'https://idp.test/b' }),
    });
    const c = createUsersClient({ baseUrl: APP_ORIGIN });
    await c.session.stepUp.startOidc('google');
    await c.me.credentials.startOidcLink('google');
    expect(calls.map((x) => x.credentials)).toEqual(['include', 'include']);
  });
});

describe('unauthenticated handling', () => {
  const appClient = createUsersClient({ baseUrl: APP_ORIGIN });

  async function until(cond: () => boolean): Promise<void> {
    for (let i = 0; i < 100 && !cond(); i++) await new Promise((r) => setTimeout(r, 5));
  }

  function dead401(): RecordedCall[] {
    return mockFetch({
      ...ROUTES,
      'GET /v1/auth/host': () => REMOTE_DISCOVERY,
      'GET /v1/me': () => errorReply(401, 'unauthenticated'),
    });
  }

  test('remote: a 401 that refresh cannot repair re-runs the remote sign-in with the return path', async () => {
    setStoredToken(jwtFixture('child'));
    dead401();
    await discoverAuthHost();
    const err = await appClient.me.get().catch((e: unknown) => e);
    expect((err as ApiRequestError).status).toBe(401);
    await until(() => location.assigned.length > 0);
    // Not the local login path.
    expect(location.hrefs).toEqual([]);
    expect(location.assigned).toHaveLength(1);
    const url = new URL(location.assigned[0]!);
    expect(url.origin + url.pathname).toBe(AUTHORIZE_URL);
    expect(url.searchParams.get('client_id')).toBe('app-todo');
    expect(url.searchParams.get('state')).toBe(getStoredSignInState());
    expect(getStoredHandoffVerifier()).not.toBeNull();
    expect(getStoredSignInReturnPath()).toBe('/boards/7?tab=a');
    // The dead tab session was cleared first.
    expect(getStoredToken()).toBeNull();
    expect(getStoredRefreshToken()).toBeNull();
    expect(getStoredProfileUuid()).toBeNull();
  });

  test('remote: an unsafe current path resumes at /', async () => {
    location.restore();
    location = stubLocation(`${APP_ORIGIN}/a:b/c`);
    setStoredToken(jwtFixture('child'));
    dead401();
    await discoverAuthHost();
    await appClient.me.get().catch(() => undefined);
    await until(() => location.assigned.length > 0);
    expect(getStoredSignInReturnPath()).toBe('/');
  });

  test('remote: a revoked session (refresh answers 401) also re-authorizes', async () => {
    signedInTab();
    mockFetch({
      ...ROUTES,
      'GET /v1/auth/host': () => REMOTE_DISCOVERY,
      'GET /v1/me': () => errorReply(401, 'unauthenticated'),
      'POST /v1/auth/token': () => errorReply(401, 'users.session_revoked'),
    });
    await discoverAuthHost();
    await appClient.me.get().catch(() => undefined);
    await until(() => location.assigned.length > 0);
    expect(location.assigned).toHaveLength(1);
  });

  test('loop guard: a second automatic re-authorize is refused, the tab stays put and the failure is published', async () => {
    dead401();
    await discoverAuthHost();
    setStoredToken(jwtFixture('child'));
    await appClient.me.get().catch(() => undefined);
    await until(() => location.assigned.length > 0);
    // The page comes back from the host still unauthenticated (new page load:
    // the discovery cache is rebuilt, the tab's sessionStorage survives).
    setStoredToken(jwtFixture('child-2'));
    await appClient.me.get().catch(() => undefined);
    await until(() => events.some((e) => e.type === 'sign_in_failed'));
    expect(location.assigned).toHaveLength(1);
    expect(location.hrefs).toEqual([]);
    const failed = events.find((e) => e.type === 'sign_in_failed');
    expect(failed && failed.type === 'sign_in_failed' && failed.error.code).toBe('users.sign_in_loop');
  });

  test('the configured onUnauthenticated handler still wins in remote mode', async () => {
    const seen: string[] = [];
    configureUsersApi({ onUnauthenticated: (ctx) => seen.push(ctx.returnPath) });
    setStoredToken(jwtFixture('child'));
    dead401();
    await discoverAuthHost();
    await appClient.me.get().catch(() => undefined);
    await until(() => seen.length > 0);
    expect(seen).toEqual(['/boards/7?tab=a']);
    expect(location.assigned).toEqual([]);
    expect(getStoredSignInState()).toBeNull();
  });

  test('local mode: a 401 still redirects to the local login path', async () => {
    setStoredToken(jwtFixture('child'));
    mockFetch({ ...ROUTES, 'GET /v1/me': () => errorReply(401, 'unauthenticated') });
    await appClient.me.get().catch(() => undefined);
    expect(location.hrefs).toEqual(['/auth/login']);
    expect(location.assigned).toEqual([]);
  });
});

describe('logout target', () => {
  const appClient = createUsersClient({ baseUrl: APP_ORIGIN });

  test('local: the app API', async () => {
    signedInTab();
    const calls = useLocal();
    await appClient.session.logout();
    expect(calls[0]!.origin).toBe(APP_ORIGIN);
    expect(calls[0]!.path).toBe('/v1/session/logout');
  });

  test('remote: the host API', async () => {
    signedInTab();
    const calls = await useRemote();
    await appClient.session.logout();
    expect(calls[0]!.origin).toBe(HOST_ORIGIN);
    expect(calls[0]!.path).toBe('/v1/session/logout');
  });
});
