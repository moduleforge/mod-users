# Exercise Hostile Host And Multi-Origin Refusal In Open-Redirect Matrix

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses findings ZV8V and Sg8t of this plan. It makes the open-redirect security matrix actually exercise a hostile `r.Host` and asserts that a multi-origin app with no redirect origin named is refused, not accepted on any registered origin. The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop.

## Metadata

tier: sonnet-med
security_review: required

## Requirements

1. The hostile-headers variant of TestSecurityMatrix_OpenRedirect sets the request's r.Host to evil.example.test, for example through a hostCall option or a Host key that the helper maps to req.Host. Every existing hostCall caller behaves the same as before.
2. The vector "multi-origin app, no origin named" requires a non-200 refusal (the invalid-input answer on redirect_origin that pickRedirectOrigin returns), not any registered origin.
3. The final subtest ("whatever the headers carry") exercises the hostile r.Host as well.

## Validation

1. The security matrix integration test passes on an ephemeral, uniquely named postgres:16 container through the existing harness. Do not use port 5433, and add no new scripts or Makefile targets.
2. A temporary local mutation that builds redirect_url from r.Host, or picks the first origin for a multi-origin app, makes the test fail. Revert the mutation before committing.
3. `make lint` passes.

## References

- Finding ZV8V: a finding in this plan's `plan/findings.yaml`.
- Finding Sg8t: a finding in this plan's `plan/findings.yaml`.

## Status

Outcome: succeeded (2026-12-01). hostCall now maps a "Host" header key to req.Host; the multi-origin no-origin-named vector requires a non-200 refusal naming redirect_origin. Validation: matrix passes on an ephemeral postgres:16 container; mutations (redirect_url from r.Host, first-origin pick) each fail the test and were reverted; make lint passes. Files: api/internal/integration/host_cookie_integration_test.go, api/internal/integration/auth_host_security_integration_test.go.
