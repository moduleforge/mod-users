# Spend the Handoff Code on Every Refused Redemption

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Make a `login_handoff` code single use for every refused redemption: when the verifier is correct but the redemption is refused for a gate or liveness reason, the consumption commits before the refusal returns, so the code cannot be retried for the rest of its 60 second life. Today only a verifier mismatch commits; `ErrSessionRevoked` and `ErrAppLoginNotGranted` roll the transaction back (`inTx`, `api/internal/service/session_service.go`). **Security-sensitive; review required.** Runs after phase 6 task 001, which rewrites the same function.

## Requirements

1. In `ExchangeHandoff` (`api/internal/service/session_flows.go`), classify refusals after `ConsumeTokenInTx` succeeds and the verifier matches:
   - **Spend and refuse** (commit the consumption, write nothing else, return the refusal after the commit): a challenge with no session (`ErrInvalidCredentials`), a session or delegated parent that is not live (`ErrSessionRevoked`), the app gate refusing every profile (`ErrAppLoginNotGranted`), a `ProfileUnavailable` refusal, and the step-up action from the app's `login` gate if the redemption can surface it. Audit the function after task 001 for any other refusal and classify it.
   - **Roll back**: internal errors (database failures, unexpected states), so a transient failure does not burn a code a correct client could redeem.
2. Nothing but the consumption may commit on a refusal: no refresh lineage, no host cookie digest, no observation. Structure the code so the refusal path returns from the transaction closure before any of those writes (for example a `refusal error` captured in the closure, closure returns `nil`, refusal returned after `inTx`, generalizing the current `spent` flag). Keep the verifier-mismatch path's behavior and its indistinguishable `ErrInvalidCredentials`.
3. Update `ExchangeHandoff`'s doc comment to state the single-use rule: every redemption attempt that reaches a matching code spends it, whatever the outcome, except an internal error; a request with no verifier is refused before the code is read and leaves it usable.
4. **Matrix steps** (`api/internal/integration/auth_host_security_integration_test.go`):
   - `TestSecurityMatrix_AccessGate` "redemption refused when the grant is removed after authorize": after the refusal, restore the grant and re-present the same code with the correct verifier; it answers `401 users.invalid_credentials`.
   - `TestSecurityMatrix_Codes` parent-revoked case: after the refusal, re-presenting the code answers `401 users.invalid_credentials` (the parent stays dead, so also assert the challenge row's `consumed_at` is set).
   - Assert no refresh-token row was created for the child by a refused redemption.
   - Add the steps to the suite header's case table.
5. Service-level unit or integration test that an injected internal error after consumption leaves the code unconsumed (only if the existing seams allow it without new production hooks; otherwise state why it is covered by review).
6. Commits end with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

- `make build.api`, `make test`, `make lint` pass.
- Integration suites pass on an ephemeral `postgres:16` container (unique name, Docker-assigned port, never 5433; command in the [plan overview](../overview.md#validation-for-every-implementation-task)).
- The new matrix steps fail against the pre-change `ExchangeHandoff` (verify by reasoning or a local revert, then restore).
- `git diff --stat` (excluding `plan/`) touches only `api/internal/service/session_flows.go` (and its tests) and `api/internal/integration/`.

## Metadata

architectural_impact: true

## References

- [Code survey notes](../notes/code-survey.md#refused-redemption-e).
- [Auth host design, Session model](../../docs/mf-standards/architecture/auth-host-design.md#session-model) — the decided single-use statement (after the phase 4 bump).

## Status

- **Outcome:** succeeded (2026-12-03).
- **Change:** `ExchangeHandoff` (`api/internal/service/session_flows.go`) records every refusal of a consumed code in a closure-captured `refused` error, returns `nil` from the transaction closure before any other write, and returns the refusal after the commit. Spend-and-refuse: wrong verifier, code with no session (`ErrInvalidCredentials`), dead session or dead delegated parent (`ErrSessionRevoked`), `ErrAppLoginNotGranted`, `ProfileUnavailable`, and the app `login` gate's step-up action (surfaced by `sessionViews` through the gate; `landHandoff` now returns it and `ErrAppLoginNotGranted` as `refusal`, split by the new `gateRefusal` helper). Roll back: every other error (database failures, missing session or user rows). A missing verifier is refused before the code is read. Doc comment states the single-use rule.
- **Audit after task 001:** no other refusal exists in the function; `loadSessionContext`, `GetUserByEntityID`, `factorDefaultProfile`, `mintRefreshInTx`, `tokenResponse` and `issueHostCookieOnceInTx` fail only on internal errors.
- **Matrix** (`api/internal/integration/auth_host_security_integration_test.go`): new `wantSpentAndUnminted` helper (challenge `consumed_at` set, no refresh token on the code's session); revoked-parent case re-presents the code and expects `401 users.invalid_credentials`; grant-removed case restores the grant, re-presents, expects `401 users.invalid_credentials`, then removes the grant for the next subtest; header case table updated.
- **Pre-change failure:** the revoked-parent steps fail against the start of this task (`ErrSessionRevoked` rolled back, so the retry answered `401 users.session_revoked` and `consumed_at` stayed null). The grant-removed redemption is a `ProfileUnavailable` refusal of a profile-bound code, which task 001 already committed, so its new steps pass at the start of this task and fail only against the function before task 001.
- **Requirement 5 (internal-error rollback test):** covered by review. `inTx` takes a concrete `*pgxpool.Pool` and the `newQ` seam swaps only the querier, so a service unit test has no live transaction to consume in; the integration package cannot reach the unexported seams, and forcing a post-consumption database failure there would need a test-only trigger, which is schema outside the baseline.
- **Validation:** `make build.api`, `make test`, `make lint` pass; integration suites (authz, config, integration) pass on an ephemeral `postgres:16` container on a Docker-assigned port; diff outside `plan/` touches only `session_flows.go` and the security matrix test.
- **Finding filed:** durable docs state only the verifier and profile-refusal spends (documentation).
