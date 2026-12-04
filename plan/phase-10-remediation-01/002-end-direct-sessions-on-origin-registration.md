# End Direct Sessions of an App When It Becomes a Registered Client App

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task remediates the finding `CLqL` recorded in this plan's plan/findings.yaml. An app that already holds live direct (non-delegated) sessions can become a registered client app without those sessions being ended, so a session carrying a client app's audience can exist outside a host delegation. This task revokes the app's live direct sessions in the same transaction that registers the origin, so that every session carrying a client app's audience is a delegated child of a host session.

The work targets the plan branch plan/auth-host-hardening-decisions and lands through the ordinary per-task loop (implement, validate, review, commit on that branch).

## Requirements

1. When `AppClientOriginService.RegisterOriginInTx` (`api/internal/service/client_origins.go`) registers an origin for an app, revoke that app's live non-delegated sessions (`app_id` equal to the app, `parent_session_id IS NULL`) in the same transaction. Afterwards every session carrying a client app's audience is a delegated child of a host session.
2. Registering an origin the app already has stays a no-op, and the revocation is idempotent.
3. Add a security-matrix step to `api/internal/integration/auth_host_security_integration_test.go`. Sign in directly to an app that has no client origin, register an origin for that app, then assert that refreshing the direct session is refused with `users.session_revoked`.
4. Files likely touched: `api/internal/service/client_origins.go`, `model/queries/sessions.sql` (regenerate sqlc output if a query changes), `api/internal/integration/auth_host_security_integration_test.go`.

## Validation

1. The new matrix step passes on an ephemeral `postgres:16` container with a unique container name and its own Docker-assigned port (never port 5433). The step fails without the change.
2. `make build.api`, `make test` and `make lint` pass. The `./internal/integration/...` suite passes.

## References

- Finding `CLqL` in this plan's plan/findings.yaml: direct sessions of an app survive the app's registration as a client app, leaving a client-audience session outside any host delegation.

## Status

Outcome: succeeded (2026-12-03). `RegisterOriginInTx` revokes the app's live direct sessions (reason `admin`) after a new registration, via the new `RevokeDirectSessionsOfApp` query; a repeated registration changes nothing. The new matrix step in `TestSecurityMatrix_DirectSignIn` passes, and fails without the service change. `make build.api`, `make test`, `make lint` and the `./internal/integration/...` suite pass on an ephemeral postgres:16 container.

Files: `api/internal/service/client_origins.go`, `model/queries/sessions.sql`, `model/db/sessions.sql.go`, `model/db/querier.go`, `api/internal/integration/auth_host_security_integration_test.go`.
