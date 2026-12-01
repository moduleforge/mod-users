# Preserve The Page Query In The OIDC Step-Up Return Path

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses findings yIRg, 3Eog, and LQIN of this plan. It makes the OIDC step-up return path keep the page query string, so that a step-up started from the authorize page returns to `/auth/authorize` with its OAuth parameters intact. The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop.

## Metadata

tier: sonnet-med
security_review: required

## Requirements

1. `StepUpDialog.startProvider` in `gui/src/components/step-up-dialog.tsx` passes `window.location.pathname + window.location.search` as the step-up return path, validated with `isSafeReturnPath`, and passes `undefined` when the value is unsafe.
2. After an OIDC step-up started from `AuthorizePage` on `/auth/authorize`, the tab returns to the same path with `client_id`, `code_challenge`, `code_challenge_method` and `state` intact; `AuthorizePage` then runs its normal two-step flow (`confirmation_required`, then `confirm`) without the invalid-link error.
3. The OIDC return page (`gui/src/components/oidc-callback-page.tsx`) still accepts the return value only when `isSafeReturnPath` holds, so it treats the value as site-relative only; a query-bearing value is neither double-decoded nor turned into an off-site navigation.
4. Password and email-code step-up factors behave as they do today. No new scripts or Makefile targets.

## Validation

1. A step-up-dialog test: with `window.location` at `/auth/authorize?client_id=a&code_challenge=c&code_challenge_method=S256&state=s`, choosing an OIDC provider calls `session.stepUp.startOidc` with that full path-plus-query as the return path; an unsafe location yields `undefined`.
2. An oidc-callback-page test: a fragment with `stepped_up=1` and a url-encoded return path with query routes back to the exact path and query, and an unsafe return value falls back to the default.
3. An authorize-page test shows the query survives the step-up round trip and the page reaches the confirmation step.
4. The GUI test suite and `make lint` pass through the existing Make targets. Never use the shared Postgres on port 5433.

## References

- Finding yIRg: a finding in this plan's `plan/findings.yaml`.
- Finding 3Eog: a finding in this plan's `plan/findings.yaml`.
- Finding LQIN: a finding in this plan's `plan/findings.yaml`.

## Status

Outcome: succeeded (2026-12-01). `StepUpDialog.startProvider` now passes `pathname + search`, gated by `isSafeReturnPath`, else `undefined`. Tests added in `gui/src/components/step-up-dialog.test.tsx`, `oidc-callback-page.test.tsx`, `authorize-page.test.tsx`. GUI suite (635 pass) and `make lint` (tsc) pass. Source: `gui/src/components/step-up-dialog.tsx`.
