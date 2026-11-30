# Host Cookie

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Implement the host cookie (user decision D1) exactly as the host-cookie section of `docs/mf-standards/architecture/auth-host-design.md` specifies, so the host's `AuthorizePage` can find the live host session when no host tab holds a token. This is a deliberate, recorded deviation from mod-users' bearer-only, no-authentication-cookie contract and a **security-review item**. Implementation task.

## Requirements

1. Follow the contract doc for the cookie's name, value shape (an opaque reference resolving only to the live host session, stored hashed per the schema task), `SameSite`, `Path`, when the host sets it, and whether a singleton host sets it. Fixed rules regardless: `HttpOnly`, `Secure` (omitted only in `DEPLOY_MODE=local` over plain `http` if the contract doc allows it), host-only (no `Domain` attribute), `Path` scoped to the authorize and logout endpoints, honor `USERS_COOKIE_PATH` the way `oidc_state` does (`docs/cookie-path.md`), lifetime no longer than the session's.
2. **Set** on host sign-in as the contract doc names (for example every token response of a host-audience interactive sign-in: login, register, email-code verify, handoff for a host-audience session, bootstrap), only on a host (never in remote mode). Each new sign-in replaces the previous reference.
3. **Read** only by `POST /v1/session/authorize` and the logout endpoint the contract doc names, through code confined to those handlers or a middleware mounted on exactly those paths. On authorize, the cookie is used only when no bearer is presented, and only to locate a live, host-audience, non-delegated, non-impersonation session, which then goes through the same checks as a bearer-authenticated authorize. A cookie never yields an access token for the host, never authenticates any other route, and a bearer always takes precedence.
4. **CSRF**: authorize-by-cookie relies on PKCE plus `state` (an authorize triggered cross-site yields a code only the client tab's verifier can redeem). Add whatever the contract doc additionally requires (for example an `Origin` or `Sec-Fetch-Site` check that the authorize request comes from the host GUI origin, or `SameSite=Strict`). A state-changing cookie-authenticated request from a foreign origin is refused.
5. **Clear** on host logout (`Max-Age=0` with matching attributes) and revoke the reference server-side; a reference whose session is revoked or expired resolves to nothing. Child (in-app) logout does not clear it.
6. **CORS**: if the host GUI and API are different origins, the cookie-carrying authorize call needs credentialed CORS for exactly the host GUI origin on exactly that path; implement only what the contract doc's origin model requires and never credentialed CORS for client origins.
7. GUI side is not in this task, but expose what the GUI needs (for example authorize accepting `credentials: 'include'` from the host GUI) and document the request shape in `api/openapi.yaml`.
8. **Tests**: handler and integration tests for: cookie attributes on set and on clear (assert every attribute); authorize with cookie only succeeds for a live host session; with a revoked, expired, delegated or impersonation session it is refused; the cookie is ignored on every other route (for example `/v1/me`, `/v1/session/switch`) and never yields an access token; bearer precedence; logout clears it; remote mode never sets it; the CSRF check refuses a foreign-origin request.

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

- [Auth host design note](../notes/auth-host-design.md) — D1.
- `docs/mf-standards/architecture/auth-host-design.md` — the host-cookie rules.
- `api/internal/auth/oidc_cookie_path.go`, `api/internal/config/cookie_path.go`, `docs/cookie-path.md` — the existing cookie pattern.
- `api/internal/handlers/session/handler.go`, `api/internal/handlers/auth/login.go`, `api/internal/handlers/auth/token.go`.

## Checkpoint hints

- After set and clear helpers with attribute tests.
- After authorize-by-cookie and the CSRF check.
- After the integration tests.
