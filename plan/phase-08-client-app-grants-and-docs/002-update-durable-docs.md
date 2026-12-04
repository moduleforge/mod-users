# Update Durable Docs for the Decided Model

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Rewrite mod-users' durable prose docs so they state the model phases 5-8 implemented, in the current tense and with no history. Documentation task: follow the [project documentation standards](flow-mcp:d/project-documentation-standards) the repo's docs already use; `docs/architecture.md` and the spec's architectural sections get a further conformance review in phase 9.

## Requirements

1. Read the completed task documents of phases 5-8 (their status sections record final error codes, configuration names and defaults, and the verified client-app grant set) and the bumped contract `docs/mf-standards/architecture/auth-host-design.md`.
2. Update these files, each where the topic already lives (extend existing sections; do not add parallel lists):
   - `README.md`: "Configuration" table (the authorize `Retry-After`; the handoff and token rate-limit and trusted-proxy variables, if phase 7 task 002 landed; `AUTH_HOST_URL`'s row lists the unmounted principals, parties and profiles writes); "Auth host and client apps" (client-app grants per the verified evidence: `EXECUTE` on `mod_users.owning_party_gate`, `mod_users.session_liveness` and `mod_users.access_row_permitted`, `SELECT` on exactly the verified tables, no access to `mod_users.oidc_config`, `mod_users.oidc_providers`, the client-origin registry or any session table; the host-only write routes are not mounted on a client app and answer `404`; direct sign-in naming a client app is refused; the child acts as the host token's profile); "Party profiles and managed users" (which routes a client app serves).
   - `docs/architecture/sessions-and-tokens.md`: "Why the entry points are `SECURITY DEFINER`" (replace the permission-error and no-`SELECT` sentences with the verified grant statement and the unmounted routes); "The OIDC handoff code" and "Delegated child sessions" (single-use on every refused redemption; the child acts as the host token's profile when available at redemption, else the landing chain; the confirmation names that profile); "The host cookie" gate order step 2 (a failed bearer is `401 unauthenticated`); "Login landing and profile switching" (a handoff from authorize prefers the challenge's profile); the "Rules" table rate-limit row (`429 rate_limited` with `Retry-After`) and the handoff and token limits; "Client contract" (client-app sessions only through authorize and handoff).
   - `docs/mod-users-spec.md`: the delegated-sessions bullet (only by authorize; direct sign-in refused for client apps; single use; acting profile), the `POST /v1/session/authorize` checklist entry (`401 unauthenticated`, `Retry-After`), the handoff and token entries (rate limits), the sign-in entries (the refusal and its code), the principals and parties entries (not mounted on a client app), the `auth_challenges` data-model row (the profile column), and the "Rate limiting and lockout" residual-risk bullet (restate what is and is not limited).
   - `docs/consumer-upgrade-notes.md`: the auth host section's "New environment" and "Database grants" bullets (verified grant set, no OIDC tables), plus consumer-facing entries for the changed constructor signatures (`NewPrincipalsHandler`, `NewPartiesHandler` take the remote host), the unmounted routes, the sign-in refusal code, the authorize `401` code and `Retry-After`. This file records consumer-facing changes; keep it in its own established voice.
   - `docs/architecture.md`: the data-model `SECURITY DEFINER` bullets and D32/D33 as far as they state grants, route surface, handoff single use or rate limits (phase 9 reviews the rest).
   - `docs/cors.md`: the client-origin allow-list is the origins registered by unarchived apps, and a `429` from handoff or token carries CORS headers for a registered origin.
   - `AGENTS.md`: only if a statement there now disagrees (the `auth_challenges` description, the remote-mode route note).
3. Style: current model only; no plan, phase, task or finding citation, ordinal or id; banned phrases absent from added or changed lines: `deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly`. Links are repo-relative and every anchor resolves.
4. Do not edit `docs/mf-standards/` (a submodule) or `plan/` summaries. Commits end with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

- `git diff -U0 -- README.md AGENTS.md docs/*.md docs/architecture/*.md | grep '^+' | grep -nE "deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly"` prints nothing (report pre-existing hits separately).
- `git diff -U0 -- README.md AGENTS.md docs | grep '^+' | grep -niE "plan/|phase[- ]?[0-9]|task [0-9]|finding"` shows no plan, phase, task or finding citation (review any hit by hand).
- `grep -rn "no SELECT on any\|permission error" README.md docs/architecture.md docs/architecture/sessions-and-tokens.md docs/consumer-upgrade-notes.md` finds no client-app statement contradicting the verified grants.
- Every changed file's links and `#anchors` resolve (extract with grep; check target files exist and fragments match GitHub-style heading slugs).
- The same fact (grant set, unmounted routes, refusal code, `401` code, single use, acting profile, rate limits) reads the same in every file that states it.
- `git diff --stat` (excluding `plan/`) touches only `README.md`, `AGENTS.md`, `docs/` (outside `docs/mf-standards/`) and `api/openapi.yaml` (prose only).

## Metadata

architectural_impact: true

## References

- The completed task documents of phases 5-8 (inputs, not content to cite).
- [Auth host design](../../docs/mf-standards/architecture/auth-host-design.md) — the contract these docs implement.

## Checkpoint hints

- After `README.md` and `docs/architecture/sessions-and-tokens.md`.
- After the spec, consumer notes, architecture and CORS docs.

## Status

Outcome: succeeded (2026-12-04). Updated `README.md`, `AGENTS.md`, `docs/architecture.md`, `docs/architecture/sessions-and-tokens.md`, `docs/mod-users-spec.md`, `docs/consumer-upgrade-notes.md` and `docs/cors.md` to the decided model: the verified client-app grant set and `credential_safe_details`, the unmounted host-only routes, the direct sign-in refusal, authorize `401`/`Retry-After`, handoff single use on every refused redemption (including an unavailable profile; step 4 of the handoff section and the three spec passages), the acting profile, the handoff, token and refresh-failure limits, `AUTH_TRUSTED_PROXIES` and the clientip trust rule, `/64` keying for IPv6, and per-process limiters. The stale spec "Rate limiting and lockout" bullet (line 423) now states what is and is not limited. The stale `UseRefreshToken` comment in `model/queries/sessions.sql` is corrected and `model/db/` regenerated with `sqlc generate` (comment-only diff).

Validation: banned-phrase grep on added lines prints nothing; the plan/phase/task/finding grep prints nothing; the grant-contradiction grep finds only consistent statements; the only new in-document link target (`#delegated-child-sessions`) exists; the substantive diff touches only `README.md`, `AGENTS.md`, `docs/` and the sqlc source and generated files the sqlc comment fix requires.
