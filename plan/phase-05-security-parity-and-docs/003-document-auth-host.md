# Document Auth Host

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Describe the shipped auth host in mod-users' own docs, reverse the "not an SSO provider / no authorization endpoint" non-goals for registered first-party apps only (D3), and fix followup OKCp. Doc-only task. Durable docs state behavior directly; they never link or name plan documents, plan paths, ordinals or finding ids, and never link outside the repo (link the contract doc at `./mf-standards/architecture/auth-host-design.md` relative to `docs/`). The architect review of `docs/architecture.md` follows in the next phase; this task may edit it where the feature text below needs it, but leaves the structural review to that task.

## Requirements

1. **`docs/mod-users-spec.md`**: a new key use case (sign in once at the host and open apps), the new routes in the API checklist (`GET /v1/auth/host`, `POST /v1/session/authorize`, the client-audience rule on `/v1/session/*`), the data model rows (`sessions.parent_session_id`, `app_client_origins`, host-cookie state), security requirements (delegation rules, D6, child lifetime D5, child-only logout D2, audience rules, the client-credentials audience gate, dynamic CORS, the host cookie as the one documented exception to "no route reads an authentication cookie" with its rules), and the non-goal rewrite: "first-party authorization host for registered apps; not an OIDC issuer, no OIDC ID tokens, discovery document or third-party clients". Update every sentence that still says "no route reads an authentication cookie" or "Bearer-only" so it carries the exception precisely.
2. **`docs/architecture/sessions-and-tokens.md`**: delegated child sessions, liveness with the parent clause and the DEFINER entry points (and why), the cascade, refresh/fork/switch/step-up of a child at the host, and the client contract changes (remote sign-in, `authHostUrl`, the two pages, the host cookie's narrow role).
3. **`README.md`**: `AUTH_HOST_URL` (and any companion setting) in the configuration table; the requirement that a client app pins `AUTH_ACCEPTED_AUDIENCES` (enforced at startup) and that a host (MFManager) must pin its own; a short "Auth host and client apps" paragraph; correct the "Bearer tokens only: no route reads an authentication cookie" sentence.
4. **`docs/cors.md`**: the dynamic client-origin policy on token, handoff and session routes, without credentials; unchanged static policy elsewhere.
5. **`docs/consumer-upgrade-notes.md`**: a section for consumers: baseline changed in place (drop and recreate databases), new env, the manifest/facade additions, the GUI route to mount (`USERS_GUI_ROUTES.authCallback`), the host's `AuthorizePage`, MFManager's obligations (register client origins, `invite_only = true`, `login` grants for owners and declared peer service principals, pin `AUTH_ACCEPTED_AUDIENCES`, inject `AUTH_HOST_URL`, stop injecting a signing key), and what consumers delete (their bespoke callback, managed auth gate, identity guard, the `mfidp` verifier).
6. **OKCp**: in `docs/consumer-upgrade-notes.md` (the nonce bullet around L98) and `docs/oidc-troubleshooting.md` (the `oauth: nonce mismatch` row around L133), and `README.md` if it says the same: the nonce requirement applies to authorization-code OIDC providers only; remove the "MFManager token endpoint must echo it" claim (the `mfidp` handoff is retired; managed apps now sign in through the auth host). Do not mention the followup id.
7. Check `AGENTS.md` and `docs/architecture.md` for the sentences the change falsifies ("Every function is `SECURITY INVOKER`", "no route reads an authentication cookie", the routes table, the GUI library paragraph) and correct them minimally.
8. Only if a touched file already carries an open followup about the access-token `typ` helper or similar doc nits (none was found in mod-users' followups while planning), fix it in passing; otherwise do nothing for it.

## Validation

- `grep -rn "SSO provider\|not implement an OIDC issuer" docs README.md` shows only the reworded, scoped non-goal.
- `grep -rn "token endpoint must echo\|MFManager token endpoint" docs README.md` returns nothing.
- `grep -rn "AUTH_HOST_URL" README.md docs/mod-users-spec.md docs/consumer-upgrade-notes.md` matches each file.
- `grep -rn -E "plan/|phase-0|OKCp|CuU9|fViZ" README.md AGENTS.md docs --include=*.md | grep -v "docs/mf-standards"` returns nothing new.
- Link check: run `bash /Users/zane/.local/share/sdlcforge-flow-source/versions/1.0.0-alpha.87-e5ff361348c0/plugins/flow/scripts/check-link-chain.sh --project-root <task worktree root> --format text` and confirm no new broken link or unreachable doc and an empty plan-links section; if the tool is unavailable, check every new relative link and anchor by hand.

## Metadata

doc_only: true

## Assumptions

- Phases 2 to 4 are merged; read the shipped code and `api/openapi.yaml` for exact names. Parallel-eligible with the two test tasks.

## References

- [Auth host design note](../notes/auth-host-design.md).
- `docs/mf-standards/architecture/auth-host-design.md` — the contract to link.
- `docs/mod-users-spec.md`, `docs/architecture/sessions-and-tokens.md`, `README.md`, `docs/cors.md`, `docs/consumer-upgrade-notes.md`, `docs/oidc-troubleshooting.md`, `AGENTS.md`, `gui/README.md`.

## Checkpoint hints

- After the spec.
- After sessions-and-tokens and README.
- After cors, consumer notes and the OKCp fix.
