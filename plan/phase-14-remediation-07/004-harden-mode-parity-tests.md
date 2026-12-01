# Strengthen Session Parity And Host-Mode Static Tests

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses findings wKR9 and uLtk of this plan. It makes the singleton-vs-managed `GET /v1/session` parity check compare nested response shape rather than only top-level member names, and it hardens the host-mode static tests so that `AUTH_HOST_URL` reads built by string concatenation or through named constants are detected and the exported-API scan is verified to reach known packages. The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop.

## Metadata

tier: sonnet-med
security_review: not required

## Requirements

1. The singleton-vs-managed GET /v1/session parity compares the response shape recursively (nested member names of profile, profiles and session fields) or compares bodies after normalizing volatile values (uuids, timestamps, tokens). It no longer compares only sorted top-level names.
2. TestAuthHostURLIsReadOnlyInConfig also detects AUTH_HOST_URL built by *ast.BinaryExpr string concatenation and through named string constants outside api/internal/config.
3. TestNoExportedAPITakesARunMode asserts that the scan reached specific known packages (for example api/internal/server and model/db) instead of a bare floor of 100 exported functions.

## Validation

1. `make test` passes, and the parity integration test passes on an ephemeral, uniquely named postgres:16 container through the existing harness. Do not use port 5433, and add no scripts or Makefile targets.
2. Temporary local mutations (a nested field differing between modes; a concatenated `"AUTH_HOST_" + "URL"` read outside config) make the respective tests fail. Revert them before committing.
3. `make lint` passes.

## References

- Finding wKR9: a finding in this plan's `plan/findings.yaml`.
- Finding uLtk: a finding in this plan's `plan/findings.yaml`.

## Status

Outcome: succeeded (2026-12-01). The GET /v1/session parity now compares recursive member-path shape; the AUTH_HOST_URL scan resolves concatenations and named constants; the exported-API scan asserts it reached api/internal/server, api/internal/config and model/db. `make test`, `make lint` and the full integration package (ephemeral postgres:16) pass; both mutations failed the tests as expected and were reverted.

Files: api/internal/integration/auth_host_parity_integration_test.go, api/internal/config/host_mode_static_test.go
