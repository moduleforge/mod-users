# Update Architecture Docs

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Review and update mod-users' architecture and spec docs so they reflect the changes this plan implemented: the remote-mode route surface, the authorize `401` rule, the `login_handoff` challenge's profile column and the child's acting profile, the refusal of direct sign-in for client apps, single-use handoff codes, the `rate_limited` responses and handoff and token limits, and the verified client-app grant set. Run the `update-architecture-docs` task procedure.

## Requirements

- **Implementation task documents that surfaced the architectural implications** (inputs to read; paths relative to the plan worktree):
  - `plan/phase-05-remote-routes-and-authorize-401/001-unmount-host-write-routes-remote.md`
  - `plan/phase-05-remote-routes-and-authorize-401/002-authorize-bearer-failure-unauthenticated.md`
  - `plan/phase-06-handoff-and-sign-in-hardening/001-child-acts-as-host-token-profile.md`
  - `plan/phase-06-handoff-and-sign-in-hardening/002-refuse-direct-sign-in-client-apps.md`
  - `plan/phase-06-handoff-and-sign-in-hardening/003-spend-code-on-refused-redemption.md`
  - `plan/phase-07-rate-limited-routes/002-handoff-token-rate-limits.md` (if it ran)
  - `plan/phase-08-client-app-grants-and-docs/002-update-durable-docs.md`
- **Files to review:** `docs/architecture.md` (Data model, including the `auth_challenges` row and the `SECURITY DEFINER` bullets; API layer and the route list; Authentication flow; the decision records D32 and D33, and any new decision record the changes warrant) and `docs/mod-users-spec.md` (found by the `docs/*-spec.md` glob). Also confirm `docs/architecture/sessions-and-tokens.md` agrees with them after the previous phase's edits.
- **role_doc:** `plugins/flow/roles/architect-backend.md`
- **Procedure:** `plugins/flow/task-procedures/update-architecture-docs/SKILL.md`.
- The architect writes durable content into the project docs and never links or names the plan task documents listed above; they are inputs, not content to reproduce.
- Current model only; banned phrases absent from added or changed lines: `deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly`. Do not edit `docs/mf-standards/`. Commits end with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

- `docs/architecture.md` and `docs/mod-users-spec.md` were each reviewed against every listed task document; the report names each section changed or confirmed correct.
- `git diff -U0 -- docs | grep '^+' | grep -nE "deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly"` prints nothing.
- No added line names a plan path, phase, task or finding id.
- Every link and `#anchor` in the changed files resolves.
- `git diff --stat` (excluding `plan/`) touches only `docs/` outside `docs/mf-standards/`.

## Status

Outcome: succeeded (2026-12-04). `docs/architecture.md`, `docs/mod-users-spec.md` and `docs/architecture/sessions-and-tokens.md` were reviewed against every listed task document.

Changed: architecture.md (Data model `auth_challenges` row; operational requirements failure-mode bullet; the schema-placement sentence; API layer Auth, Session, Principals and Parties rows; host-mode registrar sentence; GUI `AuthorizePage` description; Authentication flow client-app sign-in paragraph; D20 authorize `401`; D25 single use on every refusal), spec (use cases 9, 11 and 19; CORS pointer), cors.md (purpose line and the deployments-without-an-allow-list section), consumer-upgrade-notes.md (OIDC config bullet).

Confirmed correct without edits: architecture.md Data model `SECURITY DEFINER` bullets, D32, D33, D34, D35, D36; spec `auth_challenges` row, authorize, handoff, token, sign-in, principals and parties entries, delegated-sessions, handoff-binding and rate-limiting bullets; sessions-and-tokens.md in full (grants, handoff, host-cookie gate order, delegated children, rate limits, client contract).

Validation: banned-phrase grep on added lines and the plan-reference grep print nothing; link and anchor check of the four changed files finds no broken target (log under `.flow/validation-logs/04-links.log`); the diff outside `plan/` touches only `docs/`.
