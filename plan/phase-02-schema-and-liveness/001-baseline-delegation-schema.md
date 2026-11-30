# Baseline Delegation Schema

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Add the data model of the auth host to the static baseline `model/migrations/sql/0100_baseline.sql`, edited in place (no new migration file), plus the sqlc queries and renames the later tasks use. Implementation task; follow `AGENTS.md` (Database migrations, Code generation) and the [auth host design note](../notes/auth-host-design.md). Security review applies to this phase.

Out of scope: `session_liveness` and the party-gate functions (the next task), any Go service or handler logic.

## Requirements

1. **`sessions.parent_session_id`** `BIGINT REFERENCES mod_users.sessions(id) ON DELETE RESTRICT`, with:
   - a partial index on `parent_session_id WHERE parent_session_id IS NOT NULL` (cascade lookups);
   - a partial unique index on `(parent_session_id, app_id) WHERE parent_session_id IS NOT NULL AND revoked_at IS NULL` (one live child per pair), with a stable name the service can map to "reuse the existing child";
   - `MF101` invariants in `mod_users.sessions_check_invariants` (extend it, keep the existing ones): on insert, a child's parent exists, has the same `principal_id`, has no `parent_session_id` (no nesting) and no `impersonator_session_id` (D6); the child has a non-null `app_id` different from the parent's `app_id`; the child is not itself an impersonation (a row cannot carry both `parent_session_id` and `impersonator_session_id`, enforced as a CHECK); `expires_at <= parent.expires_at` on insert and on any update of `expires_at`; `parent_session_id` is immutable on update.
   - Update the header comment of `sessions` and the invariant list at the top of the file.
2. **`mod_users.app_client_origins`**: `app_id BIGINT NOT NULL REFERENCES public.apps(id) ON DELETE CASCADE`, `origin TEXT NOT NULL`, `created_at`, unique `(app_id, origin)`, and an index on `origin` (CORS lookups by request origin). A CHECK that the origin is a bare lowercase `scheme://host[:port]` with no path, query, fragment, trailing slash or `*`, and `https` unless the host is `localhost` or `127.0.0.1` (local dev). Comment it as the registered browser origins of a client app, written by the host only.
3. **Host-cookie state**: read the host-cookie section of `docs/mf-standards/architecture/auth-host-design.md` (initialize the submodule first). Add the server-side storage its opaque reference needs (for example a hashed reference column on `sessions`, or a small table keyed by a hash and pointing at the host session, with expiry and revocation following the session). Store only a hash, never the raw value. If the contract doc is absent from the submodule or does not settle the cookie value's shape, halt and report instead of guessing.
4. **`login_handoff` as an authorization code**: the existing columns already bind the code (`binding_hash` = S256 `code_challenge`, `session_id` = child, so the app is the child's `app_id`; `expires_at` 60 s; `consumed_at` single use). Add a column only if the contract doc requires redemption to present `client_id` or a redirect target that must be bound explicitly; otherwise record in the table comment that the child session carries the app binding.
5. **Queries** in `model/queries/` (sqlc): create a delegated child session (with `parent_session_id`), find the live child for `(parent, app)`, list live children of a parent (for the cascade), copy a parent's factors to a child in one statement (credential ids, `asserted_acr`, `verified_at` copied, not now), app-client-origin insert/delete/list-by-app/exists-by-origin/lookup-by-app-slug-and-origin, and host-cookie reference insert/lookup/delete. Extend existing session reads (`GetSession` and the like) to return `parent_session_id`. Add the `rename` override in `model/sqlc.yaml` for the new table and run `cd model && sqlc generate`; commit the generated `model/db/`.
6. Keep every function `SECURITY INVOKER` with `SET search_path = pg_catalog, pg_temp` in this task, schema-qualify every reference, and raise `MF101` for every new session invariant.
7. **Tests**: model-level tests where the repo has them, and integration tests in `api/internal/integration` (new file, for example `delegation_schema_integration_test.go`) that insert sessions directly and assert each invariant raises `MF101` (nested child, child of an impersonation, cross-principal child, same-app child, null app, child outliving parent, parent change on update), that a second live child for the same pair hits the unique index while a revoked one does not, and that the origin CHECK refuses a path, a wildcard, a trailing slash and plain `http` for a non-local host.

## Validation

- `grep -c "parent_session_id" model/migrations/sql/0100_baseline.sql` is non-zero, and `ls model/migrations/sql` still lists only `0100_baseline.sql`.
- `cd model && sqlc generate && git diff --exit-code model/db` passes after the commit (generated code committed and current).
- `make build.model build.api` and `make test` pass.
- `make -C model compose` succeeds and the integration suites run green against an ephemeral container exactly as `AGENTS.md` "Integration tests against a throwaway Postgres" describes (unique container name, removed afterwards; never port 5433, never `users-module-postgres`).
- `make lint` passes for the model and api sub-projects, or any pre-existing failure is shown to be unrelated (compare with the base commit).

## Metadata

architectural_impact: true

## Assumptions

- The `docs/mf-standards` submodule has been bumped to include `architecture/auth-host-design.md`.
- A fresh database is acceptable everywhere (test systems; no data migration).

## References

- [Auth host design note](../notes/auth-host-design.md) — data model, invariants, code-verified findings.
- `docs/mf-standards/architecture/auth-host-design.md` — the contract, especially the host cookie.
- `model/migrations/sql/0100_baseline.sql` — `sessions` (around L792-902), `session_factors`, `auth_challenges` (around L972-1023).
- `model/queries/`, `model/sqlc.yaml`, `AGENTS.md` (Code generation, rename overrides).
- `api/internal/integration/harness_integration_test.go` — harness and database setup.

## Checkpoint hints

- After the `sessions` column, indexes and invariants.
- After `app_client_origins` and the host-cookie storage.
- After the queries and `sqlc generate`.
- After the integration tests.

## Status

- Outcome: succeeded (2026-11-30).
- Baseline: `sessions.parent_session_id`, its partial indexes, `sessions_delegation_not_impersonation`, the extended MF101 invariants, `mod_users.host_session_cookies` (SHA-256 digest per host session), `mod_users.app_client_origins` with `mod_users.app_client_origin_for_slug` in `model/migrations/sql/0100_baseline.sql`.
- Queries: `model/queries/sessions.sql`, `model/queries/app_client_origins.sql`, `model/queries/host_session_cookies.sql`; `model/sqlc.yaml` renames; regenerated `model/db/`.
- Tests: `api/internal/integration/delegation_schema_integration_test.go`.
- Validation: grep and single-migration check, sqlc regeneration, `make build.model build.api`, `make test`, `make lint`, and the authz, config and integration suites against an ephemeral container all pass.
- Decision: the host cookie digest lives in its own table because every session read selects whole rows; `login_handoff` needs no new column because the child session carries the app binding.
