# Refuse Redemption of a Delegated Handoff Code With No Bound Profile

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task remediates the findings `HGhT` and `wiuc` recorded in this plan's plan/findings.yaml. A delegated child session redeeming a handoff code whose profile is NULL currently falls through to the landing chain, which lands the child on a profile the user never confirmed. This task makes that redemption a spend-and-refuse refusal with `ProfileUnavailable("not_held")` and restricts the landing chain to non-delegated (OIDC sign-in) codes.

The work targets the plan branch plan/auth-host-hardening-decisions and lands through the ordinary per-task loop (implement, validate, review, commit on that branch).

## Requirements

1. In `ExchangeHandoff`'s `landHandoff` (`api/internal/service/session_flows.go`), when the redeemed session is a delegated child (`sess.ParentSessionID.Valid`) and the code carries no profile (`profileID == 0`), refuse with `ProfileUnavailable("not_held")` as a spend-and-refuse refusal. The landing chain must never run for a delegated child.
2. The discriminator for the landing-chain path is whether the session is non-delegated, not whether `profile_id` is NULL. Only a non-delegated (OIDC sign-in) code may land by the chain.
3. The refusal commits the code spend and mints no token and no refresh lineage, consistent with every other refused redemption.
4. Add an integration case to `api/internal/integration/auth_host_security_integration_test.go`. Authorize a delegation for a child that has no available profile, so the code is issued with a NULL profile. Then make a profile available and redeem the code. Expect `401 users.profile_unavailable`, a spent code, and no minted token. A retry answers `401 users.invalid_credentials`.
5. Files likely touched: `api/internal/service/session_flows.go`, `api/internal/integration/auth_host_security_integration_test.go`.

## Validation

1. The new integration case passes on an ephemeral `postgres:16` container with a unique container name and its own Docker-assigned port (never the Postgres instance on port 5433). The case fails against the pre-fix `landHandoff`.
2. `make build.api`, `make test` and `make lint` pass. The `./internal/integration/...` suite passes.

## References

- Finding `HGhT` in this plan's plan/findings.yaml: a delegated child with a NULL-profile handoff code reaches the landing chain at redemption.
- Finding `wiuc` in this plan's plan/findings.yaml: the landing-chain discriminator keys on `profile_id` NULLness rather than on session delegation.

## Status

Succeeded (2026-12-03). `landHandoff` in `api/internal/service/session_flows.go` now refuses a delegated child's profile-less code with `ProfileUnavailable("not_held")` (spend-and-refuse); the landing chain runs only for non-delegated sessions. New subtest in `api/internal/integration/auth_host_security_integration_test.go` (TestSecurityMatrix_Codes) fails pre-fix (200) and passes post-fix. `make build.api`, `make test`, `make lint` and the `./internal/integration/...` suite pass on an ephemeral postgres:16. The profile-less code is produced via the host-cookie authorize path with the personal profile suspended, then reactivated before redemption. `docs/architecture/sessions-and-tokens.md` updated for the same rule.
