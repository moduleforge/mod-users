# Test That The Party Gate Refuses Revoked And Expired Credentials

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task remediates finding 81oW, which reports that the party gate has no test coverage for refusal of revoked and expired credentials. The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop.

## Requirements

1. Add a subtest to `TestDefinerLiveness_RestrictedAppRole` asserting that `owning_party_gate` (via `gateFor`) returns false under the restrictive `authorizedParty` policy for a credential held by the profile's holder whose `expires_at` is in the past.
2. In the same subtest, or a sibling one, assert false for a credential held by the holder whose `revoked_at` is set.
3. Use credentials created only for this subtest, authorized for `authorizedParty` and held by `user`, and first show they return true while live. Do not revoke or expire the shared `cred` or `otherCred`, which later subtests use.
4. Test-only change: no schema, script, or Makefile changes. Run the test only on the ephemeral postgres:16 test harness and never on the shared Postgres on port 5433.

## Validation

1. The new assertions pass, and they fail if the `revoked_at` or `expires_at` predicate is removed from the credential branch of `session_meets_party_policy` (check by reasoning or with a local temporary edit that is not committed).
2. The integration suites, `make test`, and `make lint` pass, and the existing `TestDefinerLiveness_*` subtests stay green.

## References

- Finding 81oW in this plan's `plan/findings.yaml` (file `api/internal/integration/definer_liveness_integration_test.go`).

## Status

Outcome: succeeded (2026-11-30). Added subtest "gate refuses a revoked or expired credential" to TestDefinerLiveness_RestrictedAppRole in api/internal/integration/definer_liveness_integration_test.go, using subtest-only credentials shown live first. Integration suites (ephemeral postgres:16), make lint and make test passed. The predicate-removal check was done by reasoning against the credential branch of owning_party_gate (revoked_at IS NULL, expires_at > now()).
