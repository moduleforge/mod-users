# Reword Session And Cookie Contract Language

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Rewrite every durable-doc passage that states a bearer-only or no-authentication-cookie contract so it describes the session and cookie model as shipped. Doc-only task. This task owns those passages exclusively; the sibling docs task (003) writes the new feature content and leaves these sentences untouched, so the two do not edit the same lines.

The model the docs must state:

- The auth host sets a **host session cookie** so single sign-on is durable across all managed apps: a user signs in once at the host; opening any managed app, in any tab or after every host tab is closed, produces that app's delegated child session with no re-login.
- The cookie is read **only by the host's authorize and logout endpoints**, per the contract doc at `./mf-standards/architecture/auth-host-design.md` (relative to `docs/`). It resolves only to the live host session and never yields an access token.
- **Business API routes authenticate with bearer access tokens** only, held per tab in `sessionStorage` and sent as `Authorization: Bearer`. The per-tab storage rule and `credentials: 'omit'` on token, refresh and session calls to client-app and host APIs, and on handoff calls that are host-routed or cross-origin (remote-mode client apps), stay as documented; the host GUI's authorize, logout and handoff calls (handoff when the host is the local app, so the browser stores the `mf_host_session` cookie set by the exchange) are same-origin requests (`credentials: 'same-origin'`).
- The `oidc_state` cookie remains an anti-forgery state cookie of the OIDC redirect flow, and the two OIDC start POSTs keep their documented `credentials: 'include'`.

## Requirements

1. **Find every passage first.** From the task worktree root run `grep -rniE "bearer-only|bearer only|authentication cookie|auth cookie|no-auth-cookie|never in .{0,30}cookie|Bearer tokens only|only cookie the module sets|credentials: 'omit'" --include=*.md README.md AGENTS.md docs gui/README.md | grep -v "docs/mf-standards"` and treat each hit as a candidate. Known passages at planning time (line numbers drift; re-grep): `README.md` ("Bearer tokens only: no route reads an authentication cookie"); `AGENTS.md` (the `requireAuth` paragraph ending "No route reads an authentication cookie"); `docs/mod-users-spec.md` (the GUI library paragraph "Bearer-only, per-tab frontend contract"; "All authenticated endpoints require a valid bearer access token ... No route reads an authentication cookie"; the OIDC state-cookie security bullet); `docs/architecture.md` (the API layer sentence "no route reads an authentication cookie"; the GUI library paragraph "Bearer-only, per-tab frontend contract"); `docs/architecture/sessions-and-tokens.md` (the `oidc_state` paragraph, and the client-contract paragraph stating "no route reads an authentication cookie", "never in `localStorage` or a cookie", "contract (no authentication cookie) is intact"); `docs/cors.md` ("no route reads an authentication cookie", the `credentials: 'omit'` sentence); `docs/consumer-upgrade-notes.md` (the per-tab storage bullet and the "No authentication cookie" bullet under tokens, headers and cookies); `gui/README.md` ("never in cookies", "Bearer only").
2. **Rewrite each to the model above**, in present tense, as the current behavior and nothing else. Keep the facts that stay true (per-tab `sessionStorage` tokens, `Authorization: Bearer` on business routes, `oidc_state` is anti-forgery state, the OIDC start POSTs' `include`), and add the host cookie's role precisely where the sentence made a claim about cookies: its purpose (durable SSO across managed apps), who reads it (the host's authorize and logout endpoints only), what it never does (authenticate a business route, yield an access token), and that business routes use bearer tokens. State the same-origin point once where the GUI contract is described: the host's GUI and API are served from one origin, so the authorize and logout calls send the cookie as a first-party request.
3. **Durable docs describe the current model only.** No historical narrative and none of the phrases "deviation", "exception", "previously", "used to", "no longer", "replaces", "instead of the old", "was bearer-only", and no framing of the cookie as something the contract tolerates or carves out. Where an existing sentence says "one documented exception to `credentials: 'omit'`" for the OIDC start POSTs, restate it as a plain rule ("the two OIDC start calls send `credentials: 'include'` so the browser stores the `oidc_state` cookie") rather than leaving exception wording. If the word "exception" appears in a touched file for a reason unrelated to the cookie contract (for example a Go exception type), leave it and note it in the report; the grep in Validation is scoped to the lines this task edits.
4. **Scope boundaries.** Do not add new feature content (routes, data model, env table, CORS policy, consumer checklist, non-goal reversal): task 003 owns it. Do not edit `docs/mf-standards/`. Never link or name plan documents, ordinals or finding ids, and never link outside the repo; link the contract doc as `./mf-standards/architecture/auth-host-design.md` from `docs/` files and `./docs/mf-standards/architecture/auth-host-design.md` from the root.
5. If 003 has not merged when this task starts, halt and report; the passages must be reworded against the final text.

## Validation

- Re-run the requirement 1 grep. Every remaining hit states the model above (bearer for business routes; cookie read only by authorize and logout) or is the `oidc_state` / OIDC start statement; list any hit left unchanged with the reason.
- `git diff -U0 | grep '^+' | grep -niE "deviation|exception|previously|used to|no longer|replaces|instead of the old|was bearer-only"` returns nothing (the added lines are clean). Also run `grep -niE "deviation|exception|previously|used to|no longer|replaces|instead of the old|was bearer-only" README.md AGENTS.md docs/architecture.md docs/mod-users-spec.md docs/architecture/sessions-and-tokens.md docs/cors.md docs/consumer-upgrade-notes.md gui/README.md` and account for each hit (unrelated usages only; none about cookies or the bearer contract).
- `grep -rniE "no route reads an authentication cookie|contract \(no authentication cookie\)|never in cookies|Bearer-only" README.md AGENTS.md docs gui/README.md | grep -v "docs/mf-standards"` returns nothing.
- `grep -rn -E "plan/|phase-0|OKCp|CuU9|fViZ" README.md AGENTS.md docs gui/README.md --include=*.md | grep -v "docs/mf-standards"` returns nothing new.
- Link-chain check: run `bash /Users/zane/.local/share/sdlcforge-flow-source/versions/1.0.0-alpha.87-e5ff361348c0/plugins/flow/scripts/check-link-chain.sh --project-root <task worktree root> --format text` and confirm no new broken link or unreachable doc and an empty plan-links section; if unavailable, check every new relative link and anchor by hand.

## Metadata

doc_only: true

## Assumptions

- The host cookie task (phase 3, 004) and the GUI tasks are merged, so the cookie's shipped name, path and set/read points are known; read the shipped code and `api/openapi.yaml`, and the contract doc, for exact facts.
- The sibling docs task (003) is merged first (this task runs after it, not in parallel, because both edit the same files).

## References

- [Auth host design note](../notes/auth-host-design.md) — D1 and the host-cookie, same-origin and CORS sections.
- [Document auth host task](./003-document-auth-host.md) — owns the feature content; this task owns the contract wording.
- `docs/mf-standards/architecture/auth-host-design.md` — the contract to link.
- The files named in requirement 1.

## Checkpoint hints

- After the spec and architecture docs.
- After sessions-and-tokens, cors and consumer notes.
- After README, AGENTS.md and gui/README.md, then the greps.

## Status

Outcome: succeeded (2026-12-01). Reworded the bearer-only and exception passages in `docs/mod-users-spec.md`, `docs/architecture.md`, `docs/architecture/sessions-and-tokens.md`, `docs/consumer-upgrade-notes.md` and `gui/README.md`; README.md, AGENTS.md and `docs/cors.md` already stated the model. Validation greps clean for the edited lines; remaining hits of the banned words are unrelated usages. `docs/mf-standards/` is empty in this worktree, so the contract link could not be opened. Link-chain log: `.flow/validation-logs/05-link-chain.log`.
