# Correct Stale Cookie Statements In The API Reference And OIDC Handler

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses findings `SWjE` and `mJGZ` recorded in this plan's plan/findings.yaml. The work targets the plan branch plan/managed-login-auth-host and lands through the ordinary per-task loop.

## Requirements

1. api/openapi.yaml Authentication section states that business routes authenticate with the bearer only, and that POST /v1/session/authorize and POST /v1/session/logout also read the mf_host_session host cookie when no bearer is presented. It no longer claims that no route reads an authentication cookie.
2. The stateCookieName comment in api/internal/handlers/auth/oidc.go describes oidc_state as the OIDC flow's state cookie without claiming it is the only cookie the module sets.
3. Current-model wording only, with no banned phrases.
4. The commit message must end with a blank line, then the line `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

1. grep -n 'no route reads an authentication cookie' api/openapi.yaml and grep -n 'only cookie the module sets' api/internal/handlers/auth/oidc.go both return nothing.
2. The OpenAPI document still parses (any existing openapi lint or test passes). make lint and make test pass.
3. The banned-phrase grep on added lines returns nothing.

## References

- Finding `SWjE`: a finding in this plan's plan/findings.yaml.
- Finding `mJGZ`: a finding in this plan's plan/findings.yaml.

## Status

Outcome: succeeded (2026-12-01). Edited api/openapi.yaml (Authentication section) and api/internal/handlers/auth/oidc.go (stateCookieName comment). Greps return nothing; make lint and make test pass (log: .flow/validation-logs/02-lint-test.log).
