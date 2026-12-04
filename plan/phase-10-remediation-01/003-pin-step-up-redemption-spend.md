# Pin Spend-and-Refuse for the Step-Up Refusal at Handoff Redemption

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task remediates the findings `BAXe` and `2uRH` recorded in this plan's plan/findings.yaml. The step-up refusal raised by the app login gate at handoff redemption must spend the code and mint nothing, and that behavior is not currently pinned by any test. This task adds an integration step and a unit test that lock in the spend-and-refuse classification of the step-up refusal through `gateRefusal`.

The work targets the plan branch plan/auth-host-hardening-decisions and lands through the ordinary per-task loop (implement, validate, review, commit on that branch).

## Requirements

1. Add an integration step to `api/internal/integration/auth_host_security_integration_test.go` that drives the app login gate's step-up refusal at redemption of a profile-bound delegated code. For example, use an invite-only app whose login gate demands a fresher `auth_time` than the child's. Assert the action-required error, then `wantSpentAndUnminted`, then a retry that answers `401 users.invalid_credentials`.
2. Add a unit test of `gateRefusal` in `api/internal/service/session_flows_test.go`: a step-up error is returned as a refusal, and any other error is returned as internal.
3. Files likely touched: `api/internal/integration/auth_host_security_integration_test.go`, `api/internal/service/session_flows_test.go`.

## Validation

1. Both new tests pass. Reclassifying `isStepUpRequired` errors as internal in `gateRefusal` makes both tests fail.
2. `make test` and `make lint` pass. The `./internal/integration/...` suite passes on an ephemeral `postgres:16` container with a unique container name and its own Docker-assigned port (never port 5433).

## References

- Finding `BAXe` in this plan's plan/findings.yaml: the step-up refusal at handoff redemption has no test pinning that it spends the code.
- Finding `2uRH` in this plan's plan/findings.yaml: `gateRefusal`'s classification of step-up errors as refusals has no direct unit coverage.

## Status

Outcome: succeeded (2026-12-03). New integration step in `api/internal/integration/auth_host_security_integration_test.go` (access gate: step-up refusal at redemption spends the code, mints nothing, retry is 401 users.invalid_credentials) and new unit test `api/internal/service/session_flows_test.go`. Both fail when `gateRefusal` stops classifying step-up errors as refusals. `./internal/integration/...` passes on an ephemeral postgres:16 container; `make test` and `make lint` pass.
