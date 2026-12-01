# Singleton Managed Parity

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Prove that singleton and managed mode run the same mod-users code, differing only by `AUTH_HOST_URL`, and exercise the full managed sequence in-process: one host instance and two client-app instances over one database. Test task; security review applies. A small, local defect it uncovers is fixed in this branch with a regression test; anything larger is reported.

## Requirements

1. **Managed topology test** (new file in `api/internal/integration`, for example `auth_host_parity_integration_test.go`): build three `httptest` servers from the real composition the harness uses, over one migrated database: the host (`AUTH_HOST_URL` unset, owner role, two client apps A and B registered with origins and `invite_only = true`, the user granted `login` on both), and apps A and B (`AUTH_HOST_URL` = host, own audience pinned, verify-only keys, connected as a managed-app-shaped restricted role). Drive: host sign-in; `GET /v1/auth/host` at A (remote shape); authorize for A; redeem at the host; a business-shaped authenticated request at A succeeds; authorize for B with the same host session and no new credential; B's request succeeds; A's token is refused at B; refresh at the host for A's child; child logout of A leaves B working; host logout makes B fail on its next request and its refresh fail.
2. **Parity**: run the same session-route and authenticated-request assertions against a singleton instance (`AUTH_HOST_URL` unset, direct login with `app` = own slug) and show the code path is the same: the same `Authenticator`, the same liveness function, the same route registrars; only the remote instance suppresses session-writing routes. Add a static assertion (a test that greps or reflects) that no exported mod-users API takes a run-mode or install-mode parameter, and that `AUTH_HOST_URL` is read only in `api/internal/config`.
3. **Route surface**: assert the remote instance answers 404 on every session-writing route and the host answers them; assert a remote instance never needs a signing key.
4. **GUI parity** (`gui`, `bun test`): one test that runs the users-gui sign-in entry with a stubbed local discovery and with a stubbed remote discovery, asserting the local path is unchanged and the remote path navigates to authorize; and an `AuthCallbackPage` plus refresh round trip against stubbed host responses.
5. No new scripts or Makefile targets; the suite runs under the existing integration command in `AGENTS.md`.

## Validation

- The parity suite and all existing integration suites pass against an ephemeral `postgres:16` container per `AGENTS.md`.
- `cd gui && bun test` passes.
- `make test` and `make lint` pass.

## Assumptions

- Phases 2 to 4 are merged. Parallel-eligible with the security matrix and docs tasks; share helpers through the test package rather than copying them if both land.

## References

- [Auth host design note](../notes/auth-host-design.md) — managed sequence, singleton mode.
- `api/internal/integration/harness_integration_test.go`, `consumer_integration_test.go`.
- `gui/src/lib/auth-context.test.tsx`, `gui/src/components/oidc-callback-page.test.tsx`.

## Checkpoint hints

- After the three-instance managed topology test.
- After the singleton parity and route-surface assertions.
- After the GUI parity tests.

## Status

- Outcome: succeeded (2026-12-01).
- Added `api/internal/integration/auth_host_parity_integration_test.go`: the managed topology (host, two invite-only client apps over restricted roles, full sequence), singleton-versus-managed parity (same assertions, same Authenticator liveness statement and statement set), the route surface and the no-signing-key check. `composeStack` in `harness_integration_test.go` is the single composition behind `newStack` and the client-app and singleton instances; `definer_liveness_integration_test.go` gained `clientAppConfigFor` and `newRestrictedAppPoolTraced`, and its restricted role may read `oidc_config`, `oidc_providers` and `app_client_origins`.
- Added `api/internal/config/host_mode_static_test.go` (runs with the unit tests): `AUTH_HOST_URL` is a string literal only in `api/internal/config`; no exported function takes or returns a run-mode or install-mode value.
- Added `gui/src/lib/auth-host-parity.test.tsx`: sign-in entry under local and remote discovery (PKCE challenge bound to the stored verifier), and the callback plus a refresh at the host with the rotated token replayed on the app API.
- Validation: ephemeral postgres:16 integration run of authz, config and integration suites passed; `make test` and `make lint` passed; `go vet -tags=integration` clean. No schema, manifest or generated code changed, so `mfgen generate`, the generated build and the migration contract test were not applicable.
