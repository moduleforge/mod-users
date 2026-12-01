// Fixtures for the authorization-host tests: a page at a client app's origin,
// a scripted `fetch` that records every call, and the discovery answers.

import { resetUsersApiConfig } from '../lib/config';

export const APP_ORIGIN = 'https://app.test';
export const HOST_ORIGIN = 'https://host.test';
export const AUTHORIZE_URL = `${HOST_ORIGIN}/auth/authorize`;

export const REMOTE_DISCOVERY = {
  mode: 'remote',
  api_base_url: HOST_ORIGIN,
  authorize_url: AUTHORIZE_URL,
  client_id: 'app-todo',
} as const;

export interface RecordedCall {
  method: string;
  url: string;
  /** `url` without its origin. */
  path: string;
  origin: string;
  body: unknown;
  headers: Record<string, string>;
  credentials: RequestCredentials | undefined;
}

export const jsonResponse = (body: unknown, status = 200): Response =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });

export const errorReply = (status: number, code: string): Response =>
  jsonResponse({ error: { code, message: `${code} message` } }, status);

type Reply = Response | object | undefined;
export type Handler = (call: RecordedCall, index: number) => Reply | Promise<Reply>;

/**
 * Scripts `fetch` by "METHOD /path" (origin-agnostic; assert the origin on the
 * recorded call). Unscripted routes answer 404.
 */
export function mockFetch(routes: Record<string, Handler>): RecordedCall[] {
  const calls: RecordedCall[] = [];
  globalThis.fetch = (async (url: string, init: RequestInit = {}) => {
    const parsed = new URL(String(url), APP_ORIGIN);
    const call: RecordedCall = {
      method: init.method ?? 'GET',
      url: String(url),
      path: parsed.pathname + parsed.search,
      origin: parsed.origin,
      body: typeof init.body === 'string' ? JSON.parse(init.body) : undefined,
      headers: (init.headers ?? {}) as Record<string, string>,
      credentials: init.credentials,
    };
    calls.push(call);
    const route = routes[`${call.method} ${call.path}`];
    if (!route) return errorReply(404, 'not_found');
    const reply = await route(call, calls.length - 1);
    if (reply instanceof Response) return reply;
    if (reply === undefined) return new Response(null, { status: 204 });
    return jsonResponse(reply);
  }) as unknown as typeof fetch;
  return calls;
}

export interface LocationStub {
  assigned: string[];
  hrefs: string[];
  restore: () => void;
}

const realLocation = Object.getOwnPropertyDescriptor(window, 'location');

/** Replaces `window.location` with a recording stub at `url`. */
export function stubLocation(url: string): LocationStub {
  const u = new URL(url);
  const stub: LocationStub = {
    assigned: [],
    hrefs: [],
    restore: () => {
      if (realLocation) Object.defineProperty(window, 'location', realLocation);
    },
  };
  Object.defineProperty(window, 'location', {
    value: {
      pathname: u.pathname,
      search: u.search,
      hash: u.hash,
      origin: u.origin,
      get href() {
        return url;
      },
      set href(v: string) {
        stub.hrefs.push(v);
      },
      assign(v: string) {
        stub.assigned.push(v);
      },
    },
    configurable: true,
    writable: true,
  });
  return stub;
}

/** Spies on every localStorage write; returns the keys written. */
export function spyOnLocalStorage(): { writes: string[]; restore: () => void } {
  const writes: string[] = [];
  const original = Storage.prototype.setItem;
  Storage.prototype.setItem = function (this: Storage, key: string, value: string) {
    if (this === window.localStorage) writes.push(key);
    return original.call(this, key, value);
  };
  return {
    writes,
    restore: () => {
      Storage.prototype.setItem = original;
    },
  };
}

export function resetAll(): void {
  resetUsersApiConfig();
  sessionStorage.clear();
  localStorage.clear();
}
