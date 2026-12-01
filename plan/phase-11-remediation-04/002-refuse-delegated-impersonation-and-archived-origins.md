# Refuse Impersonation From Delegated Sessions And CORS For Archived Apps

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses findings `eVOk` and `0FYF` recorded in this plan's plan/findings.yaml. The work targets the plan branch plan/managed-login-auth-host and lands through the ordinary per-task loop.

## Requirements

1. ImpersonationService.Start refuses with ErrImpersonationNotAllowed when the caller's live session has parent_session_id set (a delegated child), before any authorization or write.
2. Optionally, the mod_users.sessions_check_invariants trigger in model/migrations/sql/0100_baseline.sql (edited in place, no new migration file) refuses an impersonation whose impersonator_session_id names a delegated child. If added, Start maps the invariant error to ErrImpersonationNotAllowed as it does today.
3. AppClientOriginExists (model/queries/app_client_origins.sql) is true only for an origin registered by an app whose entity is not archived (archived_at IS NULL), matching the LiveClient rule in the authenticator's audience facts. model/db is regenerated with sqlc, never hand-edited.
4. The commit message must end with a blank line, then the line `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

1. An integration test: a delegated child token calling Start (service level, bypassing the route audience gate) is refused with ErrImpersonationNotAllowed and creates no session.
2. An integration test: after the owning app is archived, a preflight or actual request from its registered origin to /v1/auth/token gets no CORS headers, and a live app's origin still does.
3. cd model && sqlc generate leaves no diff beyond the intended query. make test and make lint pass. Integration suites pass on an ephemeral uniquely named postgres:16 container (never 5433). mfgen generate, the generated cmd/server build and the nested migrationcontract test pass.

## References

- Finding `eVOk`: a finding in this plan's plan/findings.yaml.
- Finding `0FYF`: a finding in this plan's plan/findings.yaml.

## Status

Outcome: succeeded (2026-12-01). Validation: new integration tests, `make test`, `make lint`, authz/config/integration suites on an ephemeral postgres:16, the app-mfmanager migrationcontract test (scratch modfile pointing mod-users/model at the worktree) and `mfgen generate` plus a generated cmd/server build all pass.

Changed: `api/internal/service/impersonation.go` (Start refuses a delegated child), `model/migrations/sql/0100_baseline.sql` (sessions trigger refuses an impersonation of a delegated child; new `mod_users.app_client_origin_is_live` function), `model/queries/app_client_origins.sql` and regenerated `model/db`, `api/internal/server/client_cors.go` (comment), `docs/architecture.md`, `api/internal/integration/refusals_integration_test.go`.
