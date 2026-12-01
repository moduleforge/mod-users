# Host Cookie

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Implement the host cookie (user decision D1) exactly as the host-cookie section of `docs/mf-standards/architecture/auth-host-design.md` specifies, so the host's `AuthorizePage` can find the live host session when no host tab holds a token. The cookie makes single sign-on durable across all managed apps (sign in once at the host; any managed app, in any tab or after every host tab is closed, gets its delegated child session with no re-login). It is a **security-review item**. Implementation task.

Deployment premise: the host's GUI and API are served from one origin by a front door routing by URL path (API paths to the API service, everything else to the GUI service, GUI at `/`; separate services; no `/gui` prefix). The cookie is therefore a same-origin, first-party cookie for authorize and logout, and `SameSite=Lax` or `Strict` works without credentialed CORS.

## Requirements

1. Follow the contract doc for the cookie's name, value shape (an opaque reference resolving only to the live host session, stored hashed per the schema task), `SameSite`, `Path`, when the host sets it, and whether a singleton host sets it. Fixed rules regardless: `HttpOnly`, `Secure` (omitted only in `DEPLOY_MODE=local` over plain `http` if the contract doc allows it), host-only (no `Domain` attribute), `Path` scoped to the authorize and logout endpoints, honor `USERS_COOKIE_PATH` the way `oidc_state` does (`docs/cookie-path.md`), lifetime no longer than the session's.
2. **Set** on host sign-in as the contract doc names (for example every token response of a host-audience interactive sign-in: login, register, email-code verify, handoff for a host-audience session, bootstrap), only on a host (never in remote mode). Each new sign-in replaces the previous reference.
3. **Read** only by `POST /v1/session/authorize` and the logout endpoint the contract doc names, through code confined to those handlers or a middleware mounted on exactly those paths. On authorize, the cookie is used only when no bearer is presented, and only to locate a live, host-audience, non-delegated, non-impersonation session, which then goes through the same checks as a bearer-authenticated authorize. A cookie never yields an access token for the host, never authenticates any other route, and a bearer always takes precedence.
4. **CSRF**: authorize-by-cookie relies on PKCE plus `state` (an authorize triggered cross-site yields a code only the client tab's verifier can redeem). Add whatever the contract doc additionally requires (for example an `Origin` or `Sec-Fetch-Site` check that the authorize request comes from the host GUI origin, or `SameSite=Strict`). A state-changing cookie-authenticated request from a foreign origin is refused.
5. **Clear** on host logout (`Max-Age=0` with matching attributes) and revoke the reference server-side; a reference whose session is revoked or expired resolves to nothing. Child (in-app) logout does not clear it.
6. **No credentialed CORS**: because the host GUI and API are one origin, authorize and logout are same-origin requests (`credentials: 'same-origin'` from the GUI) and need no CORS change. Do not add credentialed CORS for the host GUI origin or any client origin. If the contract doc's origin model demands it anyway, halt and report.
6a. **Cookie scoping across hosts on one hostname**: cookies ignore ports, so a host on `localhost:3200` and other hosts or apps on other `localhost` ports would share a host-only cookie jar. The cookie name and `Path` must be scoped so one host's cookie can never be read by, overwritten by or cleared by another host or app on the same hostname with a different port, per the contract doc. Implement what the contract doc specifies (for example a per-host name derived from the host's slug or origin, and the `Path` scoping of requirement 1), and document that local runs use distinct hostnames per host (for example `mfmanager.localhost`) or rely on that name and `Path` scoping; if the contract doc does not settle this, halt and report the question. `__Host-` prefixes need `Secure` and `Path=/`, so use them only if consistent with the endpoint-scoped `Path`.
7. GUI side is not in this task, but expose what the GUI needs (authorize and logout accept the same-origin cookie, sent by the GUI with `credentials: 'same-origin'`) and document the request shape in `api/openapi.yaml`.
8. **Tests**: handler and integration tests for: cookie attributes on set and on clear (assert every attribute); authorize with cookie only succeeds for a live host session; with a revoked, expired, delegated or impersonation session it is refused; the cookie is ignored on every other route (for example `/v1/me`, `/v1/session/switch`) and never yields an access token; bearer precedence; logout clears it; remote mode never sets it; the CSRF check refuses a foreign-origin request; **hostname/port scoping**: two hosts configured on the same hostname with different ports (for example `localhost:3200` and `localhost:3300`) do not read, overwrite or clear each other's cookie (distinct names and/or `Path` as implemented), a cookie set for one host's name is ignored by another host's authorize and logout, and the cookie name and `Path` asserted in the attribute tests are the scoped ones; a same-origin authorize with the cookie succeeds with no CORS headers involved.

## Validation

- `make build.api`, `make test`, `make lint` pass; integration suites pass on an ephemeral `postgres:16` container per `AGENTS.md`.
- `grep -rn "http.Cookie\|SetCookie\|r.Cookie(" api/internal --include=*.go | grep -v _test.go` shows the new cookie touched only in the authorize/logout path and its set/clear helper, besides the existing `oidc_state` code.
- The report states every attribute and rule chosen and quotes the contract-doc sentence each implements.

## Metadata

architectural_impact: true

## Assumptions

- The delegation and audience tasks are merged.
- If the contract doc leaves any cookie point unsettled, halt and report the question rather than choosing.

## References

- [Auth host design note](../notes/auth-host-design.md) — D1 and the same-origin deployment decision.
- `docs/mf-standards/architecture/auth-host-design.md` — the host-cookie rules.
- `api/internal/auth/oidc_cookie_path.go`, `api/internal/config/cookie_path.go`, `docs/cookie-path.md` — the existing cookie pattern.
- `api/internal/handlers/session/handler.go`, `api/internal/handlers/auth/login.go`, `api/internal/handlers/auth/token.go`.

## Checkpoint hints

- After set and clear helpers with attribute tests.
- After authorize-by-cookie and the CSRF check.
- After the integration tests.

## Status

- **Outcome:** succeeded (2026-12-01).
- **Validation:** `make build.api`, `make test` (Go unit and 458 GUI tests) and `make lint` pass; the `api/internal/authz`, `api/internal/config` and `api/internal/integration` suites pass on an ephemeral `postgres:16` container; the cookie grep shows `http.Cookie`/`http.SetCookie` for the host cookie only in its set/clear helper (`api/internal/auth/host_cookie.go`), besides the `oidc_state` code; plan-provenance check clean.
- **Affected source:** `api/internal/auth/host_cookie.go` (name, paths, set, clear, read), `api/internal/service/host_cookie.go` (issue, resolve, cookie logout, authorize preview), `api/internal/service/session_service.go`, `api/internal/service/session_flows.go`, `api/internal/service/delegation.go`, `api/internal/handlers/session/host_session.go` (request checks and the authorize/logout gate), `api/internal/handlers/session/handler.go`, `api/internal/handlers/session/authorize.go`, the sign-in handlers in `api/internal/handlers/auth/` and `api/internal/handlers/bootstrap.go`, `model/queries/app_client_origins.sql` (`AnyAppClientOriginRegistered`), `moduleforge.module.yaml`, `api/cmd/server/main.go`, `api/handlers/handlers.go`, `api/openapi.yaml`, tests (`api/internal/auth/host_cookie_test.go`, `api/internal/handlers/session/host_session_test.go`, `api/internal/service/host_cookie_test.go`, `api/internal/integration/host_cookie_integration_test.go`), docs (`docs/architecture/sessions-and-tokens.md` "The host cookie", `docs/cookie-path.md`, `docs/cors.md`, `docs/architecture.md`, `docs/mod-users-spec.md`, `docs/consumer-upgrade-notes.md`, `README.md`, `AGENTS.md`, `.env.example`, `docs/project-structure.md`).
- **Rules chosen (contract: `docs/mf-standards/architecture/auth-host-design.md`, Host cookie):** name `mf_host_session`; 256-bit CSPRNG value, SHA-256 digest per host session; `HttpOnly`, `Secure` always (contract: "the `Secure` flag holds on the local `http` front door too"), `SameSite=Strict`, no `Domain`; two cookies, `Path=<base>/v1/session/authorize` and `<base>/v1/session/logout`, `<base>` from `USERS_COOKIE_PATH` or the request prefix; `Expires` = session `expires_at`; set at every host sign-in that creates a host session (login, email code, register, guest, bootstrap, OIDC via the handoff exchange), only on a host and only while some client origin is registered (contract "Cookie setting": a singleton "serves authorize to no client app"); request checks before authentication on every authorize and every cookie-carrying logout; more than one cookie 401; cookie path answers `confirmation_required` until `confirm: true`; logout precedence per contract. Hostname/port scoping: the contract settles it by distinct hostnames and a host-only cookie (name and Path are fixed and shared by design); documented in the sessions-and-tokens host cookie section.
- **Manager decisions applied:** request checks now apply on the bearer path of authorize (findings 0DuF and br9j). Handoff verifier rule from task 002 unchanged.
