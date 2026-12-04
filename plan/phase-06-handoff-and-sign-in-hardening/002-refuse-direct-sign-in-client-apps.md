# Refuse Direct Sign-In for Registered Client Apps

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

The authorization host refuses every direct sign-in whose app is a registered client app, so a client app's session is always a delegated child of a host session (created only by authorize plus handoff) and a host logout always ends it. Today `POST /v1/auth/login` with `app=<client slug>` answers `200` with a parentless client-audience session outside the logout cascade. **Security-sensitive; review required** before the phase merges.

## Requirements

1. **Definition.** A registered client app is an unarchived app with at least one `mod_users.app_client_origins` row, the same test `isHostAudienceSession` (`api/internal/service/host_cookie.go`) and the CORS allow-list use. The host's own app (the `AUTH_DEFAULT_AUDIENCE` app with no registered origin) and an app with no registered origin stay valid sign-in targets.
2. **One resolver.** Add a sign-in app resolver on `SessionService` (for example `ResolveSignInApp`, or extend `ResolveApp` only if no non-sign-in caller uses it; client-credentials minting must keep accepting a client app slug) that returns the unknown-app error as today and refuses a registered client app with `403`, top-level `error.code` `forbidden` and detail code `users.direct_sign_in_not_allowed` (add it beside the other `users.*` codes and to `api/openapi.yaml`'s error code list), message stating that the app signs in through its authorization host.
3. **Every entry point, before any credential work.** Password login and email-code verify (`signIn` and its callers in `session_flows.go`), guest sign-in (`api/internal/handlers/auth/anonymous.go`, and `LoginWithDeviceToken`), and registration (`api/internal/handlers/auth/register.go`) resolve the app through it before verifying a password, consuming or counting an email code, creating a user or credential, or sending mail. A refused request creates no session row, sets no host cookie, writes no `login` observation, and leaves an email code usable. Order the check per [HTTP error precedence](../../docs/mf-standards/architecture/http-error-precedence.md): request-shape `400`s first, then this refusal.
4. **Defence in depth.** `createSessionRow` (`api/internal/service/session_service.go`), shared by `StartSessionInTx` and `CreateSessionInTx`, refuses a non-zero `AppID` that is a registered client app with the same error. Delegated children are created by `CreateDelegatedSession` and are unaffected.
5. **OIDC and bootstrap.** OIDC sign-in and the bootstrap create sessions with no app. Pin that with a test (an OIDC sign-in's redeemed token has the host audience and its session has no `app_id`), and document in the code comment of the OIDC session creation that no app is ever carried.
6. **Rework the security matrix** (`api/internal/integration/auth_host_security_integration_test.go`). The step "token whose audience is a client app: refused" (`TestSecurityMatrix_DelegationSources`) must obtain its client-audience token through authorize plus handoff (the suite has `env.delegate`). Grep every integration test for direct sign-ins naming a client app (`"app":` with a seeded client slug, `loginRaw`, register or anonymous helpers) and convert them the same way; a sign-in naming an app with no registered origin may stay.
7. **Refusal cases** in the matrix, one sub-test per method naming a registered client app: password login, email-code verify (assert the code still redeems for a host sign-in afterwards), register (assert no user row was created), guest sign-in, and the defence-in-depth check (a direct `StartSessionInTx` with the client app id is refused). Each asserts `403 forbidden` / `users.direct_sign_in_not_allowed`, no tokens in the body, no `Set-Cookie: mf_host_session`, and no new session row for the app. Add the cases to the suite header's case table.
8. Commits end with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

- `make build.api`, `make test`, `make lint` pass.
- Integration suites pass on an ephemeral `postgres:16` container (unique name, Docker-assigned port, never 5433; command in the [plan overview](../overview.md#validation-for-every-implementation-task)).
- `grep -rn "users.direct_sign_in_not_allowed" api` finds the definition, the openapi entry and the tests.
- `grep -rnE "loginRaw\(.*\"app\"" api/internal/integration` finds no direct sign-in naming a registered client app.
- `git diff --stat` (excluding `plan/`) touches only `api/internal/service/`, `api/internal/handlers/auth/`, `api/internal/integration/` and `api/openapi.yaml`.

## Metadata

architectural_impact: true

## Assumptions

- The refusal code is `403 forbidden` with detail `users.direct_sign_in_not_allowed`; the upstream contract names no code. If the docs-mf-standards slice named one, use that instead and report it.
- App existence is already observable on these public routes (`users.app_unknown`), so a distinct refusal for client apps reveals nothing new.

## References

- [Code survey notes](../notes/code-survey.md#direct-sign-in-for-client-apps-d).
- [Auth host design, Roles and Host selection](../../docs/mf-standards/architecture/auth-host-design.md#roles) — the decided rule (after the phase 4 bump).

## Status

- **Outcome:** succeeded (2026-12-03).
- **Validation:** `make build.api`, `make test`, `make lint` pass; integration suites (`authz`, `config`, `integration`) pass on an ephemeral `postgres:16` container on a Docker-assigned port; the `users.direct_sign_in_not_allowed` grep finds the definition, openapi entries and tests; no `loginRaw` sign-in names a registered client app (remaining ones name apps seeded with no origin); the diff outside `plan/` touches only `api/internal/service/`, `api/internal/handlers/auth/`, `api/internal/integration/` and `api/openapi.yaml`.
- **Affected files:** `api/internal/service/session_flows.go` (`ResolveSignInApp`, `refuseClientApp`; `ResolveApp` had no non-sign-in caller and was renamed), `api/internal/service/session_service.go` (`createSessionRow` refusal), `api/internal/service/session_errors.go`, `api/internal/service/sign_in_app_test.go`, `api/internal/handlers/auth/{login,emailcode,anonymous,register,oidc_flows}.go`, `api/openapi.yaml`, `api/internal/integration/{auth_host_security,delegation,host_cookie}_integration_test.go`.
- **Notes:** the refusal case table entry is `TestSecurityMatrix_DirectSignIn`, which also pins the OIDC no-app session; the matrix's client-audience source and the other converted tests obtain client-audience tokens via `env.delegate`, and the host-cookie "other audience" checks sign in to an app with no registered origin.

## Checkpoint hints

- After the resolver and every entry point use it, with unit tests.
- After the matrix rework passes with the old cases converted.
- After the new refusal cases.
