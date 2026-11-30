# Harden Delegated Child Session Invariants And Queries

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Remediate the findings `zVQt`, `FVzZ` and `PXcj` recorded in this plan's `plan/findings.yaml`. The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop (implement, validate, review, merge into the plan branch).

Scope covers the delegated child session invariants in `sessions_check_invariants`, the session queries in `model/queries/sessions.sql`, and the regenerated `model/db/` output. Out of scope: any Go service or handler logic beyond what the tests need, and any other schema object.

## Requirements

1. Project constraints: this is a test system, so schema changes are made only in the static baseline schema file `model/migrations/sql/0100_baseline.sql`. Add no new scripts and no new Makefile targets. The `docs/mf-standards` submodule must be initialized in every task worktree with `git submodule update --init docs/mf-standards`.
2. Invariant 6 (insert of a delegated child): lock the parent row with `FOR SHARE`, and raise `MF101` when the parent is revoked or expired, or when `NEW.acr` exceeds the parent's `acr`.
3. Add a `RevokeDelegatedChildren :many` query to `model/queries/sessions.sql`. It revokes the unrevoked children of one parent, records a reason, and returns the affected rows with `RETURNING *`. It must not touch children of any other parent.
4. `GetLiveChildSession` and `ListLiveSessionsByPrincipal` exclude children whose parent is revoked or expired.
5. `CopySessionFactors` copies factors only when the child's `parent_session_id` equals the source session. Otherwise it copies nothing.
6. Re-opening an app after its child session expired while the parent remains live must succeed. The create path revokes, with reason `expired`, any unrevoked expired child of the same (parent, app) pair, in the same statement or in the same transaction before the insert. Document this behavior in the `CreateDelegatedSession` query comment.
7. Regenerate the sqlc output with `cd model && sqlc generate` and commit the result in `model/db/`.
8. Keep every function `SECURITY INVOKER` with `SET search_path = pg_catalog, pg_temp`, schema-qualify every reference, and raise `MF101` for every new invariant.
9. Update the `sessions` header comment in `0100_baseline.sql` so it describes the current invariants, and describe the behavior in current-state language only. None of the words `deviat`, `exception`, `previously`, `used to`, `no longer`, `replaces`, `instead of the old`, or `formerly` may appear in the changed text.

## Validation

1. Integration tests in `api/internal/integration/delegation_schema_integration_test.go` cover: a child under a revoked parent is refused; a child under an expired parent is refused; a child whose `acr` is above the parent's `acr` is refused; `CopySessionFactors` with a mismatched parent copies nothing; `RevokeDelegatedChildren` revokes only that parent's children; re-opening an app after its child expired while the parent is live succeeds; and live-child reads hide children of dead parents.
2. The integration suite passes against an ephemeral `postgres:16` container with a unique container name, removed afterwards; never use port 5433 and never use `users-module-postgres`.
3. `make test` and `make lint` pass, or any pre-existing failure is shown to be unrelated by comparison with the base commit.
4. The generated `model/db/` is in sync: `cd model && sqlc generate && git diff --exit-code model/db` passes after the commit.

## Metadata

architectural_impact: false

## References

- Finding `zVQt` in this plan's `plan/findings.yaml`.
- Finding `FVzZ` in this plan's `plan/findings.yaml`.
- Finding `PXcj` in this plan's `plan/findings.yaml`.
- `model/migrations/sql/0100_baseline.sql` — `sessions`, `sessions_check_invariants`.
- `model/queries/sessions.sql` — delegated session queries.
- `api/internal/integration/delegation_schema_integration_test.go` — delegation schema integration tests.

## Status

- Outcome: succeeded (2026-11-30).
- Invariant 6 (insert) reads the parent `FOR SHARE` and raises MF101 for a revoked or expired parent and for a child `acr` above the parent's; the `sessions` header comment describes the current invariants. `revoke_reason` CHECK gains `expired`.
- `CreateDelegatedSession` is one statement: a data-modifying CTE revokes an unrevoked expired child of the same (parent, app) with `expired`, and the insert's `WHERE` reads the CTE so the revocation completes first. Params struct unchanged.
- Added `RevokeDelegatedChildren :many`; `GetLiveChildSession` and `ListLiveSessionsByPrincipal` require a live parent; `CopySessionFactors` copies only when the child's parent is the source.
- `docs/architecture/sessions-and-tokens.md` lists the `expired` revoke reason (task-caused drift).
- Validation: integration suite (authz, config, integration) passed on an ephemeral postgres:16 container (removed); `make lint` and `make test` passed; sqlc output regenerated and in sync.
- Files: `model/migrations/sql/0100_baseline.sql`, `model/queries/sessions.sql`, `model/db/sessions.sql.go`, `model/db/querier.go`, `api/internal/integration/delegation_schema_integration_test.go`, `docs/architecture/sessions-and-tokens.md`.
