# Bind The Party Gate Credential And Session Branches To The Profile's Live Holder

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Remediate the findings `ykDw` and `UbmQ` recorded in this plan's `plan/findings.yaml`. The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop (implement, validate, review, merge into the plan branch).

Scope covers the credential branch and the session branch of `mod_users.session_meets_party_policy` in the static baseline schema, which `mod_users.owning_party_gate` relies on, together with the comments and documentation that describe the gate, and the integration tests that exercise it. Out of scope: any Go service or handler logic beyond what the tests need, operator-impersonation semantics inside the helpers, and any other schema object.

## Requirements

1. In `mod_users.session_meets_party_policy`'s credential branch (the `ELSIF p_credential_id` branch of `model/migrations/sql/0100_baseline.sql`), select the credential only when its `principal_id` holds `p_profile_id`, expressed as an `EXISTS` over `public.profiles` with `entity_id = p_profile_id AND holder_id = c.principal_id`. A credential not held by the profile's holder reaches the existing `NOT FOUND` branch, which returns `false`.
2. In the session branch's holder guard, also require the session to be live: `s.revoked_at IS NULL AND s.expires_at > now()`. For an impersonation session (`s.impersonator_session_id IS NOT NULL`), require `s.impersonated_profile_id = p_profile_id`. A delegated child whose parent is revoked or expired must also fail closed, so the gate answers only for sessions that `session_liveness` would accept. If a liveness predicate is deliberately left out of any branch, the function comment states why.
3. Engine behavior is unchanged for live, held sessions and credentials. Operator-impersonation semantics and the decision D/G/J/L semantics inside the helpers are untouched.
4. Update the `owning_party_gate` comment block and the baseline header comment in `model/migrations/sql/0100_baseline.sql`, `AGENTS.md` (database section), and the `SECURITY DEFINER` bullet in `docs/architecture.md`. They must state that the gate answers only for a live session, or an unrevoked credential, whose principal holds the given profile, and only for the impersonated profile in the case of an impersonation. Use current-state language only.
5. Schema changes go only in the static baseline `model/migrations/sql/0100_baseline.sql`. Add no migration file, script, or Makefile target. Do not touch the shared Postgres instance on port 5433.
6. Restricted-role tests in this area must `GRANT EXECUTE` on the DEFINER functions explicitly, because `PUBLIC` EXECUTE is revoked on them. A restricted role that relies on implicit `PUBLIC` access will be refused and the test will fail for the wrong reason.

## Validation

1. Extend `api/internal/integration/definer_liveness_integration_test.go`, which runs on an ephemeral `postgres:16` container through the existing harness. Under a restrictive party policy, `owning_party_gate` called with another principal's credential id and the profile returns `false`, while the profile holder's own qualifying credential returns `true`.
2. In the same test file, under a restrictive policy the gate returns `false` for each of: a revoked session of the holder, an expired session of the holder, an impersonation session whose `p_profile_id` differs from its `impersonated_profile_id`, and (if implemented) a delegated child of a revoked parent. A live, qualifying session still returns `true`.
3. `make test` and `make lint` pass, the integration suites pass, and the existing `TestDefinerLiveness_*` and authorization tests stay green.

## Metadata

architectural_impact: false
difficulty: opus-med
tier: opus-med

## Status

- Outcome: succeeded (2026-11-30).
- Validation: the extended `TestDefinerLiveness_RestrictedAppRole` passed (credential holder binding; revoked and expired sessions; an impersonation asked about a profile other than its impersonated profile; an impersonation whose impersonator session is revoked; delegated children of a revoked or an expired parent; live controls return true). The full integration suites (`authz`, `config`, `integration`) passed on an ephemeral `postgres:16` container. `make test` and `make lint` passed.
- Affected files: `model/migrations/sql/0100_baseline.sql`, `api/internal/integration/definer_liveness_integration_test.go`, `AGENTS.md`, `docs/architecture.md`.
- Decisions: the session-branch liveness clause also requires a live impersonator session for an impersonation, so that it matches `session_liveness`. The credential branch also refuses an expired credential, so that it matches `credential_liveness`. The function comment explains why profile availability is left out: the per-request liveness functions apply it.

## References

- Finding `ykDw` in this plan's `plan/findings.yaml`.
- Finding `UbmQ` in this plan's `plan/findings.yaml`.
