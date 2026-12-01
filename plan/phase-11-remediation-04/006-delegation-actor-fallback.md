# Name Only An Available Profile In The Delegation Actor Fallback

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses finding `gBar` recorded in this plan's plan/findings.yaml. The work targets the plan branch plan/managed-login-auth-host and lands through the ordinary per-task loop.

## Requirements

1. In gateDelegation (api/internal/service/delegation.go), when neither the landing chain nor the acting profile selects a profile, the actor is the first available view. When none is available, the returned account carries no profile, so the cookie-path confirmation and the login observation never name a profile the child will not act as.
2. The invite-only ErrAppLoginNotGranted and not_held refusals are unchanged.
3. The commit message must end with a blank line, then the line `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

1. A unit or integration test where views[0] is unavailable and another view is available shows that the confirmation (AuthorizePreview) names the available profile. With no available view, it names no profile.
2. make test and make lint pass. Integration suites pass on an ephemeral uniquely named postgres:16 container (never 5433).

## References

- Finding `gBar`: a finding in this plan's plan/findings.yaml.

## Status

Outcome: succeeded (2026-12-01). gateDelegation returns `*ProfileView`: the landed or acting profile, else the first available view, else nil (no login observation written). `ConfirmationAccount.Profile` and `Delegation.Profile` are pointers (JSON null when none). Refusals (ErrAppLoginNotGranted, not_held) unchanged. Unit test `TestDelegationActor` covers the fallback; make test, make lint, and the integration suite (ephemeral postgres:16) pass. Files: api/internal/service/delegation.go, api/internal/service/host_cookie.go, api/internal/service/delegation_test.go.
