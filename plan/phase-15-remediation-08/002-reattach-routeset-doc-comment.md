# Reattach The routeSet Doc Comment In The Parity Test

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses finding S9IT of this plan. The `shapePaths` helper was inserted between the doc comment for `routeSet` and the `routeSet` function itself in `api/internal/integration/auth_host_parity_integration_test.go`, so the `routeSet` comment now sits above `shapePaths` and `routeSet` has no doc comment. The task moves the comment back so each function carries its own doc comment. It is a comment-only change with no behavior effect.

The work targets plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop.

## Requirements

1. The comment `routeSet is the "METHOD path" table of a composed router.` sits directly above `func routeSet` in `api/internal/integration/auth_host_parity_integration_test.go`. `shapePaths` keeps only its own doc comment.
2. No behavior change: no code, signature, test logic, or build tag is altered.

## Validation

1. Reading the file shows each function under its own doc comment: `shapePaths` directly under its own comment, and `routeSet` directly under the `routeSet` comment.
2. `make lint` passes.
3. `go vet` and a compile-only build of the integration package succeed. No database is needed for this check.

## References

- Finding S9IT in this plan's `plan/findings.yaml` (type: style, file `api/internal/integration/auth_host_parity_integration_test.go`, lines 485-509): the new `shapePaths` function was inserted between the `routeSet` doc comment and `routeSet`. The finding is cosmetic, has no behavior effect, and recommends moving the `routeSet` comment back above `func routeSet`.

## Status

succeeded, 2026-12-01. Moved the routeSet doc comment directly above func routeSet in api/internal/integration/auth_host_parity_integration_test.go. make lint, go vet -tags integration, and compile-only integration test build all passed.
