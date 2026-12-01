# Update Architecture Docs

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Update the architecture and spec docs to reflect the auth-host changes this plan implements: mod-users as a first-party authorization host, client apps as resource servers, delegated child sessions, DEFINER liveness and gate entry points, dynamic CORS, the host cookie and the users-gui remote sign-in. Architect review task.

## Requirements

- Implementation task documents that surfaced the architectural implications (read them as inputs; they are already completed when this phase runs):
  - `plan/phase-02-schema-and-liveness/001-baseline-delegation-schema.md`
  - `plan/phase-02-schema-and-liveness/002-definer-liveness-and-gate.md`
  - `plan/phase-03-auth-host-server/001-host-config-discovery-remote-mounting.md`
  - `plan/phase-03-auth-host-server/002-delegation-authorize-and-redemption.md`
  - `plan/phase-03-auth-host-server/003-audience-gates-and-dynamic-cors.md`
  - `plan/phase-03-auth-host-server/004-host-cookie.md`
  - `plan/phase-04-users-gui-host-client/001-gui-host-client-core.md`
  - `plan/phase-04-users-gui-host-client/002-authorize-and-callback-pages.md`
- Files to review and update where needed:
  - `docs/architecture.md` (overview, data model and the "Everything is `mod_users`" / `SECURITY INVOKER` paragraph, API layer table, authentication flow, GUI component library, key decisions: add decisions for the auth host, delegation, DEFINER entry points, dynamic CORS and the host session cookie, written as the current model with no deviation or exception framing, and revise D18 and D25 where they now read incompletely)
  - `docs/mod-users-spec.md` (found via the `docs/*-spec.md` glob)
  - `docs/architecture/sessions-and-tokens.md`
- `role_doc: plugins/flow/roles/architect-backend.md`
- Procedure: `plugins/flow/task-procedures/update-architecture-docs/SKILL.md`.
- The architect writes durable content into the project docs (architecture and spec files) and never links or names the plan task documents listed above. Those documents are inputs, not content to reproduce.
- The previous phase's docs tasks already edited the spec and sessions-and-tokens, and the contract-language task already reworded the bearer-only and no-authentication-cookie passages; this review confirms consistency with the shipped code and fills gaps rather than rewriting, and does not redo that rewording. If it finds a remaining passage that contradicts the host-cookie model, it fixes it in the same current-model wording.

## Validation

- `docs/architecture.md`, `docs/mod-users-spec.md` and `docs/architecture/sessions-and-tokens.md` were each reviewed; the report lists, per file, whether it changed and what.
- `grep -n "auth host\|authorization host\|parent_session_id" docs/architecture.md` matches.
- `grep -rn -E "plan/|phase-0" docs/architecture.md docs/mod-users-spec.md docs/architecture/sessions-and-tokens.md` returns nothing.
- `grep -niE "deviation|exception|previously|used to|no longer|was bearer-only" docs/architecture.md docs/mod-users-spec.md docs/architecture/sessions-and-tokens.md` shows no hit about the cookie or the bearer contract.
- The link-chain check passes for the edited files with an empty plan-links section.

## Metadata

doc_only: true

## Status

succeeded, 2026-12-01. docs/architecture.md: overview paragraph on host and client roles, D18 and D25 completed, D32 to D36 added. docs/mod-users-spec.md: one heading reworded. sessions-and-tokens.md, cors.md, consumer-upgrade-notes.md and README.md reviewed against the host, delegation, handoff, cookie, definer and CORS facts; no change needed. Provenance and wording greps clean for added text.
