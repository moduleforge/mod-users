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
