# Revoke Public Execute On Definer Functions And Bind Gate Session To Profile Holder

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Remediate the findings `4S9g`, `Mq2B`, `jk5G` and `6fPo` recorded in this plan's `plan/findings.yaml`. The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop (implement, validate, review, merge into the plan branch).

Scope covers the `session_liveness` and `owning_party_gate` DEFINER functions in the static baseline schema, the session branch of `session_meets_party_policy`, the documentation that describes the database roles, and the integration tests that exercise them. Out of scope: any Go service or handler logic beyond what the tests need, and any other schema object.

## Requirements

1. Project constraints: this is a test system, so schema changes are made only in the static baseline schema file `model/migrations/sql/0100_baseline.sql`. Add no new scripts and no new Makefile targets. The `docs/mf-standards` submodule must be initialized in every task worktree with `git submodule update --init docs/mf-standards`.
2. In `model/migrations/sql/0100_baseline.sql`, immediately after each `CREATE FUNCTION` of `mod_users.session_liveness(...)` and of `mod_users.owning_party_gate(BIGINT, BIGINT, BIGINT, BIGINT, BIGINT)`, add `REVOKE EXECUTE ON FUNCTION <signature> FROM PUBLIC;`. Issue no `GRANT` statement for either function.
3. In the session branch of `session_meets_party_policy`, fail closed when the session's principal is not the holder of `p_profile_id`. Impersonation sessions continue to pass through `impersonated_profile_id`.
4. Update the baseline header comment and the `owning_party_gate` comment in `0100_baseline.sql`, `AGENTS.md`, and the database-role section of `docs/architecture.md`. Each must state that a composing host grants EXECUTE on both DEFINER functions, and on any INVOKER wrapper that calls them, to each application role, and state what the gate can reveal. Use current-state language only. None of the words `deviat`, `exception`, `previously`, `used to`, `no longer`, `replaces`, `instead of the old`, or `formerly` may appear in the changed text.
5. Integration tests in `api/internal/integration`:
   - a role with `USAGE` on the `mod_users` schema but no explicit `EXECUTE` is refused on both `session_liveness` and `owning_party_gate`;
   - the restricted-role test in `api/internal/integration/definer_liveness_integration_test.go` grants `EXECUTE` explicitly to its role and still passes;
   - the gate returns `false` for a session whose principal does not hold the profile.
6. Keep the changes to the named files. Record any unrelated observation in the report's notes rather than editing it.

## Validation

1. The integration suite passes against an ephemeral `postgres:16` container with a unique container name, removed afterwards; never use port 5433 and never use `users-module-postgres`. The suite includes the new no-EXECUTE and wrong-holder cases.
2. `make test` and `make lint` pass, or any pre-existing failure is shown to be unrelated by comparison with the base commit.
3. A grep of every changed document for the banned history phrases listed in requirement 4 returns no new matches.

## Metadata

architectural_impact: false

## References

- Finding `4S9g` in this plan's `plan/findings.yaml`.
- Finding `Mq2B` in this plan's `plan/findings.yaml`.
- Finding `jk5G` in this plan's `plan/findings.yaml`.
- Finding `6fPo` in this plan's `plan/findings.yaml`.
- `model/migrations/sql/0100_baseline.sql` — `session_liveness`, `owning_party_gate`, `session_meets_party_policy`.
- `api/internal/integration/definer_liveness_integration_test.go` — restricted-role test.
- `AGENTS.md` and `docs/architecture.md` — database-role documentation.
