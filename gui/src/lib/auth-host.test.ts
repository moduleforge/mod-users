import { afterEach, beforeEach, describe, expect, test } from 'bun:test';
import { ApiRequestError } from '@moduleforge/core-gui';
import { discoverAuthHost, getCachedAuthHost } from './auth-host';
import { configureUsersApi, getAuthHostUrl, resetUsersApiConfig } from './config';
import {
  APP_ORIGIN,
  AUTHORIZE_URL,
  HOST_ORIGIN,
  REMOTE_DISCOVERY,
  errorReply,
  mockFetch,
  resetAll,
} from '../test-support/remote-host';

const originalFetch = globalThis.fetch;

beforeEach(() => {
  configureUsersApi({ baseUrl: APP_ORIGIN });
});

afterEach(() => {
  globalThis.fetch = originalFetch;
  resetAll();
});

describe('configureUsersApi authHostUrl', () => {
  test('accepts an https origin and strips a trailing slash', () => {
    configureUsersApi({ authHostUrl: 'https://host.test/' });
    expect(getAuthHostUrl()).toBe('https://host.test');
  });

  test('accepts http for localhost and *.localhost only', () => {
    configureUsersApi({ authHostUrl: 'http://localhost:3200' });
    expect(getAuthHostUrl()).toBe('http://localhost:3200');
    configureUsersApi({ authHostUrl: 'http://mfmanager.localhost:3200' });
    expect(getAuthHostUrl()).toBe('http://mfmanager.localhost:3200');
    expect(() => configureUsersApi({ authHostUrl: 'http://host.test' })).toThrow(TypeError);
  });

  test.each([
    ['a relative path', '/host'],
    ['an empty string', ''],
    ['a path', 'https://host.test/api'],
    ['a query', 'https://host.test?x=1'],
    ['credentials', 'https://user:pw@host.test'],
    ['a non-http scheme', 'ftp://host.test'],
    ['a backslash', 'https://host.test\\evil'],
  ])('rejects %s without changing anything', (_name, value) => {
    configureUsersApi({ authHostUrl: 'https://keep.test' });
    expect(() => configureUsersApi({ authHostUrl: value })).toThrow(TypeError);
    expect(getAuthHostUrl()).toBe('https://keep.test');
  });

  test('is null when nothing is configured or discovered, and reset clears it', () => {
    expect(getAuthHostUrl()).toBeNull();
    configureUsersApi({ authHostUrl: 'https://host.test' });
    resetUsersApiConfig();
    expect(getAuthHostUrl()).toBeNull();
  });
});

describe('discoverAuthHost', () => {
  test('asks the app API without a bearer or ambient credentials', async () => {
    sessionStorage.setItem('auth_token', 'tok');
    const calls = mockFetch({ 'GET /v1/auth/host': () => ({ mode: 'local' }) });
    await discoverAuthHost();
    expect(calls).toHaveLength(1);
    expect(calls[0]!.origin).toBe(APP_ORIGIN);
    expect(calls[0]!.credentials).toBe('omit');
    expect(calls[0]!.headers['Authorization']).toBeUndefined();
  });

  test('local mode: no host url, every call stays on the app base', async () => {
    mockFetch({ 'GET /v1/auth/host': () => ({ mode: 'local' }) });
    expect(await discoverAuthHost()).toEqual({ mode: 'local' });
    expect(getAuthHostUrl()).toBeNull();
  });

  test('remote mode: exposes the camelCase answer and fills authHostUrl', async () => {
    mockFetch({ 'GET /v1/auth/host': () => REMOTE_DISCOVERY });
    expect(await discoverAuthHost()).toEqual({
      mode: 'remote',
      apiBaseUrl: HOST_ORIGIN,
      authorizeUrl: AUTHORIZE_URL,
      clientId: 'app-todo',
    });
    expect(getAuthHostUrl()).toBe(HOST_ORIGIN);
    expect(getCachedAuthHost()?.mode).toBe('remote');
  });

  test('is cached for the page lifetime and concurrent callers share one request', async () => {
    const calls = mockFetch({ 'GET /v1/auth/host': () => REMOTE_DISCOVERY });
    const [a, b] = await Promise.all([discoverAuthHost(), discoverAuthHost()]);
    const c = await discoverAuthHost();
    expect(calls).toHaveLength(1);
    expect(a).toBe(b);
    expect(c).toBe(a);
  });

  test('a failed request is not cached: the next call asks again', async () => {
    let attempt = 0;
    const calls = mockFetch({
      'GET /v1/auth/host': () => (++attempt === 1 ? errorReply(503, 'unavailable') : { mode: 'local' }),
    });
    const err = await discoverAuthHost().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiRequestError);
    expect((err as ApiRequestError).status).toBe(503);
    expect(await discoverAuthHost()).toEqual({ mode: 'local' });
    expect(calls).toHaveLength(2);
  });

  test('a network failure is a status-0 ApiRequestError', async () => {
    globalThis.fetch = (async () => {
      throw new TypeError('down');
    }) as unknown as typeof fetch;
    const err = (await discoverAuthHost().catch((e: unknown) => e)) as ApiRequestError;
    expect(err).toBeInstanceOf(ApiRequestError);
    expect(err.status).toBe(0);
  });

  test.each([
    ['an http host', { ...REMOTE_DISCOVERY, api_base_url: 'http://host.test', authorize_url: 'http://host.test/auth/authorize' }],
    ['an api_base_url with a path', { ...REMOTE_DISCOVERY, api_base_url: `${HOST_ORIGIN}/api` }],
    ['an authorize_url on another origin', { ...REMOTE_DISCOVERY, authorize_url: 'https://other.test/auth/authorize' }],
    ['an authorize_url with a query', { ...REMOTE_DISCOVERY, authorize_url: `${AUTHORIZE_URL}?x=1` }],
    ['no client_id', { ...REMOTE_DISCOVERY, client_id: '' }],
    ['an unknown mode', { mode: 'federated' }],
    ['a non-object body', 'remote'],
  ])('rejects %s and records no host', async (_name, body) => {
    mockFetch({ 'GET /v1/auth/host': () => body as object });
    const err = (await discoverAuthHost().catch((e: unknown) => e)) as ApiRequestError;
    expect(err).toBeInstanceOf(ApiRequestError);
    expect(err.code).toBe('users.invalid_auth_host');
    expect(getAuthHostUrl()).toBeNull();
    expect(getCachedAuthHost()).toBeNull();
  });

  test('plain http is accepted for localhost hosts', async () => {
    mockFetch({
      'GET /v1/auth/host': () => ({
        ...REMOTE_DISCOVERY,
        api_base_url: 'http://mfmanager.localhost:3200',
        authorize_url: 'http://mfmanager.localhost:3200/auth/authorize',
      }),
    });
    expect((await discoverAuthHost()).mode).toBe('remote');
    expect(getAuthHostUrl()).toBe('http://mfmanager.localhost:3200');
  });

  test('a configured authHostUrl wins and must match the answered origin', async () => {
    configureUsersApi({ authHostUrl: 'https://other.test' });
    mockFetch({ 'GET /v1/auth/host': () => REMOTE_DISCOVERY });
    const err = (await discoverAuthHost().catch((e: unknown) => e)) as ApiRequestError;
    expect(err.code).toBe('users.invalid_auth_host');
    expect(getAuthHostUrl()).toBe('https://other.test');
  });

  test('a configured authHostUrl that matches the answer is accepted', async () => {
    configureUsersApi({ authHostUrl: HOST_ORIGIN });
    mockFetch({ 'GET /v1/auth/host': () => REMOTE_DISCOVERY });
    expect((await discoverAuthHost()).mode).toBe('remote');
    expect(getAuthHostUrl()).toBe(HOST_ORIGIN);
  });
});
