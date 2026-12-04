# Run Refresh Reuse Detection Before the Lineage Limit

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task remediates the findings `fjPj`, `Jg6H` and `CHxT` recorded in this plan's plan/findings.yaml. In `SessionService.Refresh`, a replay of an already-used refresh token can currently answer `429 users.refresh_lineage_limited` instead of triggering reuse revocation when the token's lineage has exhausted its failure budget. The reuse decision must come before the lineage limit, reuse the row already fetched, and the `Refresh` doc comment must describe the actual behavior.

This task is security-relevant; security review is required.

The work targets the plan branch plan/auth-host-hardening-decisions and lands through the ordinary per-task loop (implement, validate, review, commit on that branch).

## Requirements

1. In `SessionService.Refresh`, after `GetRefreshTokenByHash` resolves the presented token, a token whose `UsedAt` is set goes straight to the reuse branch (`revokeForReuse`, then `ErrRefreshReuse`) whatever the lineage's failure count. `refreshLineageExhausted` applies only to an unused token about to be rotated.
2. The reuse decision uses the row already fetched. The second `GetRefreshTokenByHash` in the `UseRefreshToken` `ErrNoRows` branch is removed. An unused token that `UseRefreshToken` still refuses (expired, or lost a race) keeps its existing outcome.
3. An expired or unknown token keeps its current outcome (`ErrSessionRevoked`). Unknown tokens still count toward no lineage, and successes never count.
4. The `Refresh` doc comment states the current behavior accurately: who can and cannot exhaust a lineage, that replaying a used token always triggers reuse revocation, and that concurrent failures can overshoot the limit slightly because the check and the record are not atomic.
5. Files likely touched: `api/internal/service/session_flows.go`, `api/internal/service/session_flows_test.go`, `api/internal/integration/`.

## Validation

1. A test exhausts a lineage (`AUTH_REFRESH_FAILURE_LIMIT` failures), then replays a used token of that lineage. It expects `ErrRefreshReuse` (401 `users.refresh_reuse` at the handler) and a revoked session, not 429.
2. A test checks that with an exhausted lineage, an unused, live token of that lineage is still refused with `ErrRefreshLineageLimited` (429, no `Retry-After`).
3. Existing `Refresh` unit and integration tests pass. `make build.api`, `make test` and `make lint` pass, and the integration suites pass on an ephemeral `postgres:16` container with a unique name and its own port (never the Postgres on :5433).

## Metadata

tier: sonnet-high

## References

- Finding `fjPj` in this plan's plan/findings.yaml: `SessionService.Refresh` consults the refresh lineage limit before reuse detection, so a used-token replay can answer 429 instead of revoking the session.
- Finding `Jg6H` in this plan's plan/findings.yaml: `Refresh` re-queries `GetRefreshTokenByHash` in the `UseRefreshToken` `ErrNoRows` branch although the row was already fetched.
- Finding `CHxT` in this plan's plan/findings.yaml: the failures-only lineage limit's doc comment does not state that a stale token of a lineage can lock it for one window and that concurrent failures can overshoot the limit.

## Status

Outcome: succeeded (2026-12-03). `SessionService.Refresh` in `api/internal/service/session_flows.go` revokes for reuse when the fetched row has `UsedAt` set, before the lineage limit; the second `GetRefreshTokenByHash` is removed. A token read as unspent that `UseRefreshToken` refuses is `ErrSessionRevoked` when its fetched `ExpiresAt` is past and reuse otherwise (lost race). The doc comment is rewritten. New integration test `TestRateLimit_UsedTokenReplayIsReuseOnExhaustedLineage` in `api/internal/integration/auth_rate_limit_integration_test.go`. Validation: `make build.api`, `make lint`, `make test` pass; `./internal/integration` suite passes on an ephemeral postgres:16.
