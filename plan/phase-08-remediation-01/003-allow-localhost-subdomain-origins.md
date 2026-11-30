# Permit Http Origins For Localhost Subdomains In Client Origin Check

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Remediate the findings `ro6k` and `HAqf` recorded in this plan's `plan/findings.yaml`. The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop (implement, validate, review, merge into the plan branch).

Scope covers the `app_client_origins_origin_format` CHECK in the static baseline schema, the `CreateAppClientOrigin` query note, and the regenerated sqlc output if the query file changes. Out of scope: any other origin rule and any Go service or handler logic.

## Requirements

1. Project constraints: this is a test system, so schema changes are made only in the static baseline schema file `model/migrations/sql/0100_baseline.sql`. Add no new scripts and no new Makefile targets. The `docs/mf-standards` submodule must be initialized in every task worktree with `git submodule update --init docs/mf-standards`.
2. The `http` branch of `app_client_origins_origin_format` accepts the hostnames `localhost`, `127.0.0.1` and anchored `*.localhost` subdomains, with an optional port. The pattern is `^http://(([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)*localhost|127\.0\.0\.1)(:[0-9]{1,5})?$`. The `https` branch is unchanged.
3. Update the baseline comment for `app_client_origins` and the `CreateAppClientOrigin` query note in `model/queries/app_client_origins.sql` so both state the rule: `http` is permitted only for `localhost`, `127.0.0.1` and their subdomains under `.localhost`; `https` is required for every other host.
4. If the query file changes, regenerate the sqlc output with `cd model && sqlc generate` and commit the result in `model/db/`.
5. Describe the rule in current-state language only. None of the words `deviat`, `exception`, `previously`, `used to`, `no longer`, `replaces`, `instead of the old`, or `formerly` may appear in the changed text.

## Validation

1. `TestDelegationSchema_OriginCheck` accepts `http://app.localhost:3200`, `http://localhost:3200` and `http://127.0.0.1:8080`. It rejects `http://evil.example`, `http://localhost.evil.com`, `http://evil.com.localhost.example`, `http://app.localhost/`, and the uppercase variants of these inputs.
2. The integration suite passes against an ephemeral `postgres:16` container with a unique container name, removed afterwards; never use port 5433 and never use `users-module-postgres`.
3. `make lint` passes, or any pre-existing failure is shown to be unrelated by comparison with the base commit.

## Metadata

architectural_impact: false

## References

- Finding `ro6k` in this plan's `plan/findings.yaml`.
- Finding `HAqf` in this plan's `plan/findings.yaml`.
- `model/migrations/sql/0100_baseline.sql` — `app_client_origins` and `app_client_origins_origin_format`.
- `model/queries/app_client_origins.sql` — `CreateAppClientOrigin` query note.
- `api/internal/integration/delegation_schema_integration_test.go` — `TestDelegationSchema_OriginCheck`.

## Status

Outcome: succeeded (2026-11-30). The `http` branch of `app_client_origins_origin_format` now accepts `localhost`, `127.0.0.1` and anchored `*.localhost` subdomains. The baseline comment and `CreateAppClientOrigin` query note state the rule, `model/db/` was regenerated, and `TestDelegationSchema_OriginCheck` covers the accepted and rejected inputs. Integration suite passed against an ephemeral postgres:16 container; `make lint` passed.

Affected files: `model/migrations/sql/0100_baseline.sql`, `model/queries/app_client_origins.sql`, `model/db/app_client_origins.sql.go`, `model/db/querier.go`, `api/internal/integration/delegation_schema_integration_test.go`.
