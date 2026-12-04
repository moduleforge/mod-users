# Authorize Rate Limit Through the Core rate_limited Helper

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Answer authorize's per-session rate-limit refusal through mod-core's reserved code: `apiresp.WriteError(w, r, apiresp.RateLimited(retryAfter))`, which writes `429` with `error.code` `rate_limited` and a `Retry-After` header. Today `api/internal/handlers/session/authorize.go` writes a literal envelope with no header. Implementation task.

## Requirements

1. Precondition: `apiresp.ErrRateLimited` and `apiresp.RateLimited` exist in the sibling `mod-core` checkout (`grep -n "func RateLimited" ../mod-core/api/apiresp/*.go` from the repo root, through the worktree's sibling links). If absent, stop and report `blocked`.
2. `sessionLimiter` (`api/internal/service/authorize_limit.go`) reports, with each decision, how long until the key's window resets (for example `allow(key) (ok bool, retryAfter time.Duration)`); `SessionService.AllowAuthorize` passes it through. Keep the counting semantics (every call counts, refused ones included), the window, the capacity bound and the eviction behavior unchanged.
3. `authorize.go`: replace the literal `WriteJSON(429, ...)` and the `codeRateLimited` constant with `apiresp.WriteError(w, r, apiresp.RateLimited(retryAfter))`. Keep the ordering (the call is counted before the body is decoded; the refusal comes after decoding). The body's message is mod-core's fixed safe message.
4. Tests: limiter unit tests for the reported duration (fresh window, mid-window, after reset; use the limiter's injectable clock); the handler test for an over-limit call asserts `429`, `error.code` `rate_limited`, a `Retry-After` header of at least 1 and at most 60, and `Content-Type: application/json`. Update any integration assertion on the authorize 429 to check the header.
5. `api/openapi.yaml`: the authorize `429` response documents `Retry-After`; reference the shared `rate_limited` error if openapi has a reusable component.
6. Commits end with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

- `make build.api`, `make test`, `make lint` pass.
- Integration suites pass on an ephemeral `postgres:16` container (unique name, Docker-assigned port, never 5433; command in the [plan overview](../overview.md#validation-for-every-implementation-task)).
- `grep -rn "codeRateLimited\|StatusTooManyRequests" api/internal` finds no hand-written 429 envelope.
- `git diff --stat` (excluding `plan/`) touches only `api/internal/service/authorize_limit.go` (and tests), `api/internal/service/delegation.go` or `session_service.go` for the pass-through, `api/internal/handlers/session/`, `api/internal/integration/` and `api/openapi.yaml`.

## References

- [Code survey notes](../notes/code-survey.md#rate-limits-f).
- [API response design, reserved core codes](../../docs/mf-standards/architecture/api-response-design.md#error-code-vocabulary) — `rate_limited` (after the phase 4 bump).

## Status

Outcome: succeeded (2026-12-03). `make build.api`, `make test`, `make lint` and the integration suites (ephemeral postgres:16, Docker-assigned port) pass. The limiter now reports the time to window reset clamped to [1s, window]; authorize answers over-limit calls through `apiresp.RateLimited`. Affected: `api/internal/service/authorize_limit.go`, `api/internal/service/delegation.go`, `api/internal/handlers/session/authorize.go`, their tests, `api/internal/integration/delegation_integration_test.go`, `api/openapi.yaml`.
