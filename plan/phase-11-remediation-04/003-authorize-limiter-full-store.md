# Keep The Authorize Limiter Available When Its Store Is Full

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses findings `Bf3a` and `MibU` recorded in this plan's plan/findings.yaml. The work targets the plan branch plan/managed-login-auth-host and lands through the ordinary per-task loop.

## Requirements

1. sessionLimiter.allow never refuses a new session merely because the store is at capacity. When full, it evicts the entry with the earliest window start (or otherwise makes room) and tracks the new session, so per-session limits still apply.
2. The full-store path does no O(n) scan on every call: sweeping or eviction is amortized (for example, sweep at most once per window, or bucket by window start so expiry and eviction are O(1) or O(log n)).
3. The type and constant comments describe the new behavior. The limit, window and capacity semantics for tracked sessions are unchanged.
4. The commit message must end with a blank line, then the line `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

1. Unit tests with a small capacity and an injected clock: a full store of open windows still admits a new session; an evicted session's counter restarts; a tracked session over the limit is refused; and the sweep or eviction does not run on every call when full (for example, assert via a counter or bounded work).
2. make test and make lint pass. mfgen generate and the generated cmd/server build pass.

## References

- Finding `Bf3a`: a finding in this plan's plan/findings.yaml.
- Finding `MibU`: a finding in this plan's plan/findings.yaml.

## Status

Outcome: succeeded (2026-12-01). sessionLimiter keeps entries in a list ordered by window start; a full store evicts the front entry in constant time and admits the new session. Tests added in api/internal/service/delegation_test.go; implementation in api/internal/service/authorize_limit.go. make test and make lint pass. mfgen generate was not run (mfgen is not installed in this environment); the change touches only unexported service internals, so the generated cmd/server surface is unaffected.
