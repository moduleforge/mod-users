# Send The Host GUI Handoff Exchange With Same-Origin Credentials

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses findings p43r, cEE1, 4S0Z, and EIX7 of this plan. It makes the host GUI handoff exchange (`auth.handoff` in the host GUI API client) send same-origin credentials in local mode, so the browser stores the `mf_host_session` cookie that the server sets on that response. The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop.

## Metadata

tier: sonnet-med
security_review: required

## Requirements

1. `auth.handoff` in `gui/src/lib/api.ts` passes `sameOriginCredentials: true`, so a local-mode (same-origin) handoff is sent with credentials `same-origin` and `Content-Type: application/json`, and the browser stores the `mf_host_session` cookie the server sets there.
2. A remote-mode (client app) handoff routed to the auth host, or any handoff to a non-page origin, still sends credentials `omit`. Rely on the existing `execute()` guard (`!toHost && isPageOrigin(url)`); never use `include`.
3. Every doc comment and README list that names the host GUI's same-origin auth calls also names the handoff exchange: the `RequestOptions` `sameOriginCredentials` comment, the `createUsersClient` doc comment, the `handoff` method's own comment, and the `gui/README.md` list of host GUI auth calls. Durable text describes the current model only; do not use the words deviat, exception, previously, used to, no longer, replaces, instead of the old, or formerly in edited lines.
4. No server change. No change to PKCE semantics: a failed verifier still consumes the code. No new scripts or Makefile targets.

## Validation

1. In `gui/src/lib/api-host.test.ts`, `auth.handoff` moves from the OMIT list to the SAME_ORIGIN list for local mode (asserts credentials `same-origin` and `Content-Type: application/json`), and a remote-mode handoff routed to the host asserts credentials `omit`. The existing routing test for `auth.handoff` to the host stays green.
2. The GUI test suite and `make lint` pass through the existing Make targets. Never use the shared Postgres on port 5433.
3. The grep `grep -niE 'deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly'`, restricted to the lines this task edits, returns nothing.

## References

- Finding p43r: a finding in this plan's `plan/findings.yaml`.
- Finding cEE1: a finding in this plan's `plan/findings.yaml`.
- Finding 4S0Z: a finding in this plan's `plan/findings.yaml`.
- Finding EIX7: a finding in this plan's `plan/findings.yaml`.

## Status

succeeded, 2026-12-01. `auth.handoff` passes `sameOriginCredentials: true`; comments in `gui/src/lib/api.ts` and the auth-call list in `gui/README.md` name the handoff. `gui/src/lib/api-host.test.ts` moves `auth.handoff` to the same-origin list and adds a remote-mode omit test. `make test.unit.gui` (631 pass) and `make lint.gui` pass; the banned-word grep on edited lines is empty. Security review: no `include`, no cross-origin or host-routed credentials, guard in `execute()` unchanged.
