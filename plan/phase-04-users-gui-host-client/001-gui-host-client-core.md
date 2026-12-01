# GUI Host Client Core

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Teach `@moduleforge/users-gui` (`gui/`) to work against a remote host: discover the host, run the PKCE/state remote sign-in, and send every session operation to the host, while keeping the local (singleton and MFManager) path exactly as it is. Implementation task; security review applies (PKCE, state, token storage). Read the host-selection, sequence and GUI parts of `docs/mf-standards/architecture/auth-host-design.md` and `docs/mf-standards/architecture/gui-app-integration.md`, and the [auth host design note](../notes/auth-host-design.md).

Out of scope: the `AuthorizePage` and `AuthCallbackPage` components and the route helper (next task).

## Requirements

1. **Config** (`gui/src/lib/config.ts`): `authHostUrl` in `UsersApiConfig` plus a getter. When the app does not set it, it is filled from discovery. Validate like the existing base URL (absolute `https` origin, `http` only for localhost). No new storage key outside the existing per-tab `sessionStorage` set.
2. **Discovery**: a client call for `GET /v1/auth/host` on the app's own API base, cached for the page lifetime, exposing `{mode, apiBaseUrl, authorizeUrl, clientId}`. Local mode leaves every request on `getApiBaseUrl()`.
3. **Routing of calls** (`gui/src/lib/api.ts`): in remote mode, `/v1/auth/token` (refresh), `/v1/auth/handoff`, `/v1/session*` (current, switch, fork, step-up password and email code, logout) go to the host's API base; business and `/v1/me` read calls stay on the app's API. Every call keeps `credentials: 'omit'`, except the host GUI's own auth calls (login, register, email-code verify, anonymous, bootstrap, authorize, logout; below); the two OIDC start POSTs keep their existing `include` exception and are not used against a remote host (OIDC step-up from a client app is unsupported unless the contract doc defines it; surface a clear error).
4. **Remote sign-in**: `signIn()` (and `AuthProvider`'s sign-in entry) branches on discovery. Local: today's `LoginForm` flow with `app` = own slug. Remote: generate a 32-byte random verifier and a random `state`, compute the S256 challenge (reuse `gui/src/lib/handoff.ts` helpers), store verifier, state and the safe return path in tab `sessionStorage` under namespaced keys, and perform a top-level navigation to `authorizeUrl?client_id=&code_challenge=&code_challenge_method=S256&state=`. Never put a token in a URL or in `localStorage`.
5. **Unauthenticated handling in remote mode**: a `401` that refresh cannot repair re-runs the remote sign-in (preserving the return path through `isSafeReturnPath`) instead of redirecting to the local login path; the configurable `onUnauthenticated` handler still wins when set. Guard against a redirect loop (for example once per page load, then show an error).
5a. **Same-origin credentials for host GUI auth calls**: the host GUI is served from the same origin as the host API (front door routing by URL path), so all of the host GUI's auth calls (login, register, email-code verify, anonymous, bootstrap, `POST /v1/session/authorize` and host logout) are same-origin requests sent with `credentials: 'same-origin'` and an `application/json` content type; otherwise the browser drops the `mf_host_session` `Set-Cookie` and does not attach the host cookie. The client currently hard-codes `credentials: 'omit'` in `gui/src/lib/api.ts`; add a per-request credentials option (internal, or a narrowly typed public option) used only for those calls, defaulting to `'omit'`, and never `'include'` for them. A client app's calls to the host API (refresh, handoff, session routes) stay `'omit'`. `authHostUrl` for the host's own GUI is its own origin, so these are same-origin by construction; if `authHostUrl` is cross-origin to the page, the option must not send credentials.
6. **Logout**: in remote mode logout calls the host's `/v1/session/logout` with the tab's child token (ending only that app's session, D2) and clears the tab's tokens.
7. **New tab**: the existing sibling fork (`gui/src/lib/fork.ts`) works unchanged within the app's origin; the fork request goes to the host (`POST {host}/v1/session/fork`). If no sibling answers, the tab re-runs the remote sign-in.
8. Export the new public API from `gui/src/index.ts` with JSDoc. Keep the library router-agnostic.
9. **Tests** (`bun test`): discovery caching; call routing in both modes (assert the URL host of each call); remote sign-in stores verifier and state only in `sessionStorage` and navigates to the right URL with S256; no token ever lands in `localStorage` (assert on a spy); unauthenticated re-authorize and loop guard; logout target in both modes; the credentials mode of every call (`'omit'` everywhere except the host GUI's auth calls: login, register, email-code verify, anonymous, bootstrap, authorize and host logout, which use `'same-origin'` with `application/json`); local mode behavior unchanged (existing tests stay green).

## Validation

- From the repo root, after building `mod-core/gui` per `AGENTS.md`: `make build.gui`, `make lint` (gui) and `cd gui && bun test` pass.
- `grep -rn "localStorage" gui/src --include=*.ts --include=*.tsx | grep -v test` shows no new use (the existing purge routine, if any, excepted).
- The report lists which calls go to the host in remote mode.

## Metadata

architectural_impact: true

## Assumptions

- Phase 3 is merged; `api/openapi.yaml` describes `GET /v1/auth/host`, `POST /v1/session/authorize` and the handoff shape.

## References

- [Auth host design note](../notes/auth-host-design.md) — sequence and host selection.
- `gui/src/lib/config.ts`, `gui/src/lib/api.ts`, `gui/src/lib/auth-context.tsx`, `gui/src/lib/handoff.ts`, `gui/src/lib/fork.ts`, `gui/src/lib/sign-in.ts`, `gui/src/index.ts`.
- `gui/README.md` — the consumer contract to keep consistent (updated in the next task).

## Checkpoint hints

- After config and discovery.
- After call routing.
- After remote sign-in, unauthenticated handling and logout.

## Status

Outcome: succeeded (2026-12-01).

Validation: `make build.gui`, `make lint` and `cd gui && bun test` (576 pass, 0 fail) pass; the `localStorage` grep over non-test sources shows no use.

Affected source (repo-relative): `gui/src/lib/config.ts`, `gui/src/lib/auth-host.ts`, `gui/src/lib/remote-sign-in.ts`, `gui/src/lib/api.ts`, `gui/src/lib/auth-context.tsx`, `gui/src/lib/handoff.ts`, `gui/src/components/require-auth.tsx`, `gui/src/index.ts`, `gui/README.md`, plus tests and `gui/src/test-support/remote-host.ts`.

Calls sent to the host API in remote mode (`credentials: 'omit'`, child bearer): `POST /v1/auth/token` (refresh), `POST /v1/auth/handoff`, `GET /v1/session`, `POST /v1/session/switch`, `/fork`, `/step-up/password`, `/step-up/email-code/request`, `/step-up/email-code/verify`, `/logout`. Business, `/v1/me` and `POST /v1/session/authorize` stay on the page's own API.

Decisions: routing keys off the synchronously known host (`authHostUrl` configured or discovered); `AuthProvider` and `signIn` run discovery. A remote 401 re-authorizes at most once per 30 s per tab (sessionStorage marker), then publishes `sign_in_failed`. `RequireAuth` without `onUnauthenticated` starts the remote sign-in in a client app.
