# Expose Retry-After on the Static CORS Policy

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task remediates the finding `Xjsw` recorded in this plan's plan/findings.yaml. The registered-client-origin CORS policy exposes `Retry-After`, but the static `CORS_ORIGINS` policy exposes only `X-Request-ID`, so a host GUI served from a different origin cannot read the delay of a `429 rate_limited` from `POST /v1/auth/token` or `POST /v1/auth/handoff`. This task adds `Retry-After` to the static policy's exposed headers.

The work targets the plan branch plan/auth-host-hardening-decisions and lands through the ordinary per-task loop (implement, validate, review, commit on that branch).

## Requirements

1. `corsOptions` in `api/internal/server/server.go` lists `Retry-After` alongside `X-Request-ID` in `ExposedHeaders`.
2. Files likely touched: `api/internal/server/server.go`, `api/internal/server/server_test.go`.

## Validation

1. A server test checks that a request from a `CORS_ORIGINS` origin gets an `Access-Control-Expose-Headers` value containing `Retry-After`, mirroring `client_cors_test.go`.
2. `make build.api`, `make test` and `make lint` pass.

## Metadata

tier: haiku-med

## References

- Finding `Xjsw` in this plan's plan/findings.yaml: the static `CORS_ORIGINS` policy (`corsOptions`) exposes only `X-Request-ID`, while the registered-client-origin policy also exposes `Retry-After`.

## Status

- Outcome: succeeded
- Date: 2026-12-03
- Validation: `make build.api` passed; `make test` passed (Go packages and GUI 639 pass / 0 fail); `make lint` passed; plan-provenance check clean.
- Validation check 1: new test `TestNew_StaticOriginExposesRetryAfter` in `api/internal/server/cors_test.go` asserts the `Access-Control-Expose-Headers` value for a `CORS_ORIGINS` origin contains `Retry-After`.
- Affected source files: `api/internal/server/server.go` (`corsOptions` `ExposedHeaders`), `api/internal/server/cors_test.go`.
- Assumptions applied: none.
