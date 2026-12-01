# Security Negative Matrix

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Add one consolidated integration suite that drives the shipped auth host through the real services, handlers, middleware and token carrier (the `api/internal/integration` harness, `httptest`) and asserts every refusal in the security model. The earlier tasks each test their own slice; this task proves the whole matrix end to end and fills gaps. Test task; security review applies. A small, local defect it uncovers is fixed in this branch with a regression test; anything larger is reported.

## Requirements

New file(s) in `api/internal/integration` (for example `auth_host_security_integration_test.go`), table-driven where it reads naturally, each case naming the threat it covers:

1. **Codes**: replayed code (second redemption refused); expired code (past 60 s; drive the clock the way existing challenge tests do); PKCE mismatch (a failed verifier at `POST /v1/auth/handoff` is refused and consumes the code; the code is single-use, so a retry with the right verifier is also refused); missing verifier (400); a code redeemed for a child whose parent has since been revoked (refused).
2. **Delegation sources**: authorize with a child token (refused), with an impersonation token (refused, D6), with a revoked or expired host session (401), with a token whose audience is a client app (refused).
3. **Audience confusion**: app A's token at app B's liveness/authenticator (refused); app A's token at the host's non-session routes (`/v1/me`, `/v1/principals`) refused with an empty `AUTH_ACCEPTED_AUDIENCES` at the host; host token at a client app refused; a token with an unknown audience refused.
4. **Client-credentials gate**: mint for an invite-only app without the grant refused; with the grant allowed; the issued `cid` token refused on the next request after the grant is removed.
5. **Access gate**: child requests refused on the next request after the `login` grant on the app is removed; redemption refused without the grant.
6. **CORS**: preflight and actual request from an unregistered origin get no CORS headers on token, handoff and session routes; a registered origin gets them there and not on another route; never `Access-Control-Allow-Credentials` for a client origin.
7. **Host cookie**: attributes (`HttpOnly`, `Secure`, `SameSite`, `Path`, no `Domain`) on set and clear; ignored on every non-authorize/logout route; never yields an access token; foreign-origin cookie-authenticated authorize refused per the CSRF rule; cleared on host logout; a revoked session's cookie resolves to nothing.
8. **Cascade and lifetime**: host logout makes both children fail on their next request and their next refresh; child logout leaves parent and sibling live; credential revocation and principal disable end children; a child never outlives its parent.
9. **Restricted role**: the authenticator and authorizer (including a party-gated authorization and a list query through an access function) run as a managed-app-shaped restricted role (no `SELECT` on session tables, no `mod_users` write) and succeed for a live child, then fail after parent revocation. Reuse the role setup from the definer-liveness suite (extract a shared helper in the test package if needed).
10. **Open redirect**: authorize never returns a redirect outside the app's registered origins, whatever the request carries.

## Validation

- The new suite and all existing integration suites pass against an ephemeral `postgres:16` container per `AGENTS.md` (unique name, removed afterwards; never port 5433).
- `make test` and `make lint` pass.
- The report includes the matrix (threat, case, test name, result) and any defect fixed or reported.

## Assumptions

- Phases 2 to 4 are merged. Parallel-eligible with the parity and docs tasks.

## References

- [Auth host design note](../notes/auth-host-design.md) — security considerations table.
- `api/internal/integration/harness_integration_test.go`, `helpers_integration_test.go`, `session_integration_test.go`, `clientcreds_integration_test.go`, `impersonation_integration_test.go`.

## Checkpoint hints

- After the code and delegation-source cases.
- After audience, client-credentials and access cases.
- After CORS, cookie, cascade, restricted-role and redirect cases.

## Status

Outcome: succeeded (2026-12-01).

- Added `api/internal/integration/auth_host_security_integration_test.go`: ten `TestSecurityMatrix_*` tests, one per requirement group, each subtest naming its threat.
- Validation: the new suite passes; `./internal/authz/...`, `./internal/config/...` and `./internal/integration/...` pass with `-tags=integration` against an ephemeral `postgres:16` (removed afterwards); `make test` and `make lint` pass.
- Tests assert current behavior: a failed PKCE verifier consumes the code, impersonation and delegated-child sources answer `users.delegation_not_allowed`, the CORS cases run through `server.New` with the registry over the stack's database, and the cookie cases use the cookie-path request checks and confirmation step.
- No defect found; no source change outside the new test file.
