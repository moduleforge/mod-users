# Authorize Bearer Failure Answers 401 Unauthenticated

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Make every refusal of `POST /v1/session/authorize` for a presented bearer that fails verification answer `401` with `error.code` `unauthenticated`, as the [authorize errors table](../../docs/mf-standards/architecture/auth-host-design.md#authorize-errors) requires. Today the bearer branch of `hostSessionGate` goes through the shared `writeAuthError`, which answers `unauthorized`, `users.session_revoked` or `users.profile_unavailable`. Implementation task. **Security-sensitive** (authentication gate): phase-gate security review.

## Requirements

1. In `api/internal/handlers/session/host_session.go`, give the authorize gate's bearer branch its own error rendering: every verification failure answers `apiresp.ErrUnauthenticated` (401, `unauthenticated`, no details): a missing or malformed `Authorization` value (`auth.ErrNoAuthHeader`), an invalid, expired or wrong-audience token (`auth.ErrInvalidToken`), and a not-live session or unavailable profile (`*auth.NotLiveError`). The bearer still never falls back to the cookie.
2. Keep unchanged: the step-up action-required response (`409 users.step_up_required`) and internal errors (`500`), which are not verification failures; the logout gate (`gateLogout`) and every other session route, which keep the shared `writeAuthError` codes; the `403` request-check refusal, which still runs first.
3. Implement it in `api/internal/auth` so the classification stays next to `writeAuthError` (for example an exported `NewRequireSessionAuthWith(a, onError)` or a small exported predicate such as `IsVerificationFailure(err) bool` that the gate uses with its own `requireAuth` variant). Do not duplicate the error classification in the handler package. Keep `check-server-error-literals.sh` (run by `make lint`) satisfied: write the refusal through `apiresp.WriteError`.
4. Tests:
   - Unit (`api/internal/handlers/session/host_session_test.go`): authorize with a malformed header, a garbage token, a token signed by another key, and an authenticator stub returning `NotLiveError` for revoked and for profile-unavailable each answer `401` with `error.code` `unauthenticated` and no details; logout with the same bearers keeps its current codes; a request failing the request checks still answers `403`.
   - Unit (`api/internal/auth`): the new classification maps each error kind as above.
   - Integration: tighten `TestSecurityMatrix_DelegationSources`' "revoked host session: 401" and "expired host session: 401" steps (`api/internal/integration/auth_host_security_integration_test.go`) to assert `error.code` `unauthenticated`; add a step for a host token whose profile has become unavailable (for example a suspended party profile). Check `host_cookie_integration_test.go` for authorize assertions on the old codes and update them.
5. `api/openapi.yaml`: the authorize operation's `401` response says every refusal without a valid host session, including a bearer that fails verification, is `unauthenticated`.
6. Commits end with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

- `make build.api`, `make test`, `make lint` pass.
- Integration suites pass on an ephemeral `postgres:16` container (unique name, Docker-assigned port, never 5433; command in the [plan overview](../overview.md#validation-for-every-implementation-task)).
- `grep -rn "users.session_revoked\|\"unauthorized\"" api/internal/integration/*authorize* api/internal/integration/auth_host_security_integration_test.go` finds no authorize assertion on the old codes.
- `git diff --stat` (excluding `plan/`) touches only `api/internal/auth/`, `api/internal/handlers/session/`, `api/internal/integration/` and `api/openapi.yaml`.

## Metadata

architectural_impact: true

## References

- [Code survey notes](../notes/code-survey.md#authorize-bearer-failure-c).
- `gui/src/components/authorize-page.tsx` treats any authorize `401` as "show LoginForm"; no GUI change is needed.

## Status

Outcome: succeeded (2026-12-03). `make build.api`, `make test`, `make lint` pass; integration suites pass on an ephemeral postgres:16 container. The authorize gate's bearer branch uses `auth.NewRequireAuthorizeBearerAuth` (classification via `auth.IsVerificationFailure`, in `api/internal/auth/middleware.go`); `api/openapi.yaml` documents the `401` as `unauthenticated`. Handler-level tests cover the malformed, garbage and foreign-key bearers; the `NotLiveError` kinds are covered with a liveness stub in `api/internal/auth/authorize_bearer_test.go`.
