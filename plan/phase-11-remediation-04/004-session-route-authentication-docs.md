# Correct The Session Route Authentication Wiring In Architecture And Consumer Notes

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses findings `RcYc` and `YTcj` recorded in this plan's plan/findings.yaml. The work targets the plan branch plan/managed-login-auth-host and lands through the ordinary per-task loop.

## Requirements

1. docs/architecture.md API layer bullet (around line 126) states that /v1/session sits behind requireOIDCConfirmed alone and that RegisterSessionRoutes authenticates its own routes: the bearer through auth.NewRequireSessionAuth, and the host cookie on authorize and logout. Its facade-test sentence matches what the facade test actually asserts for the session registrar.
2. docs/consumer-upgrade-notes.md (around lines 106 and 267) tells a hand-wired host to pass the authenticator to NewSessionHandler and mount no authentication middleware on /v1/session, consistent with the existing line-145 statement. No passage tells a host to wrap RegisterSessionRoutes in auth.NewRequireSessionAuth or to list requireSessionAuth on /v1/session.
3. D20 (docs/architecture.md around line 329) choice (1) names /v1/session as the registrar that authenticates itself, because authorize and logout also accept the host cookie. Choice (3) records that authorize, and logout when the request carries the cookie, answer 403 from the request checks before any bearer is verified, and that authorize answers 429 after 400 and before its 403 refusals. It links the host cookie section of docs/architecture/sessions-and-tokens.md.
4. The text describes the current model only. Do not add the words caught by the banned-phrase grep. Never mention plan paths, phases or finding ids in project docs. Leave the bearer-only and cookie-contract sentences owned by the later contract-rewording task untouched.
5. The commit message must end with a blank line, then the line `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

1. grep -n 'requireSessionAuth' docs/architecture.md docs/consumer-upgrade-notes.md shows no claim that the manifest or a host wrapper mounts it on /v1/session.
2. git diff -U0 | grep '^+' | grep -niE 'deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly' returns nothing.
3. The statements match moduleforge.module.yaml (the /v1/session entry lists only requireOIDCConfirmed) and RegisterSessionRoutes in api/internal/handlers/session.
4. The link-chain check (plugins/flow/scripts/check-link-chain.sh) shows no new broken link and an empty plan-links section.

## References

- Finding `RcYc`: a finding in this plan's plan/findings.yaml.
- Finding `YTcj`: a finding in this plan's plan/findings.yaml.

## Status

succeeded, 2026-12-01. Updated docs/architecture.md (API layer bullet, D20 choices 1 and 3) and docs/consumer-upgrade-notes.md (HTTP error precedence bullet, manifest route summary). Validation: requireSessionAuth now appears only in the line-145 "provides no" statement; banned-phrase grep on added lines empty; statements match the /v1/session manifest entry and RegisterSessionRoutes; plan-links section empty.
