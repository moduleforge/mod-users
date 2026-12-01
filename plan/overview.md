# Managed Login Auth Host

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Make mod-users a first-party **authorization host** and every app that composes it a **resource server**, so managed apps sign in through the shared mod-users components instead of bespoke per-app login code. This is mod-users' slice (the core) of a federated program visited in dependency order: docs-mf-standards (the contract docs, already planned), then this project, then app-mfmanager, then app-mftodo. The decided design substance is in the [auth host design note](./notes/auth-host-design.md); every task reads it.

### What must change

1. **Static baseline schema** (`model/migrations/sql/0100_baseline.sql` only; no new migration file): `sessions.parent_session_id` with lineage invariants, index and one-live-child-per-(parent, app) uniqueness; `mod_users.app_client_origins`; whatever the host cookie's opaque reference needs; the `login_handoff` challenge acting as a 60 s, single-use, PKCE-bound authorization code bound to the child session (and so to the app); `session_liveness` as `SECURITY DEFINER` with pinned `search_path` and a parent-session clause; and the other SQL entry points an app role reaches with a session token (the owning-party gate) made evaluable without `SELECT` on `sessions` or `session_factors`.
2. **Server**: `AUTH_HOST_URL` (one setting, no run-mode branching in app code); `GET /v1/auth/host`; remote-host route suppression inside mod-users' own registrars; `POST /v1/session/authorize` (host-audience, non-delegated, non-impersonation source only; creates or reuses the child with parent factors and `auth_time` copied, `aud` = app slug, child lifetime equal to the parent's); redemption through the existing `POST /v1/auth/handoff` with a parent-live check; host-only refresh, logout, switch, fork and step-up with client audiences accepted only on the session routes and acting on the token's own session; in-app logout ending only that child; parent revocation cascading to children; dynamic CORS limited to registered client origins on the token, handoff and session routes (for client apps calling host-only operations with bearer tokens); the host cookie (D1) exactly per the upstream contract doc, with its name and `Path` scoped so hosts sharing a hostname on different ports cannot share it.
3. **Access**: the existing invite-only `login` grant on the app entity, checked at delegation, at redemption and per request; the client-credentials audience gate (mint-time `login` gate, use-time gate for `cid` tokens); audience pinning support (a client app refuses to start with empty `AUTH_ACCEPTED_AUDIENCES`, and a host refuses client-app audiences off the session routes even when its own list is empty), plus the documented requirement that MFManager pins its own list.
4. **users-gui**: `authHostUrl`, discovery, the PKCE/state remote sign-in, routing every session call to the host, `AuthorizePage` (`/auth/authorize`), `AuthCallbackPage` (`USERS_GUI_ROUTES.authCallback` = `/auth/callback`), the per-tab `sessionStorage` contract preserved, and a generic route helper so a generated app writes no login code. The host GUI's auth calls (login, register, email-code verify, anonymous, bootstrap, authorize, logout, and the handoff exchange when the host is the local app) are same-origin requests with an `application/json` content type (`credentials: 'same-origin'`, a new per-request option in the client, which hard-codes `'omit'` today); every other call, including a host-routed or cross-origin handoff, stays `'omit'`.
5. **Tests**: unit, Postgres integration on ephemeral `postgres:16` containers, a security negative matrix and singleton/managed parity.
6. **Docs**: spec and architecture describe the auth host; the "not an SSO provider / no authorization endpoint" non-goals are reversed for registered first-party apps only (D3); the passages that state a bearer-only or no-authentication-cookie contract are reworded to the current model in one dedicated task; followup OKCp (misleading "token endpoint must echo the nonce" text in `docs/consumer-upgrade-notes.md` and `docs/oidc-troubleshooting.md`) is fixed in the same pass.
7. **Pin readiness** so downstream repos can `make pins.update` to the merged result (mod-users is consumed by SHA; the repo has no tagging convention, so no tag).

### What must not change

- Every business route authenticates with a bearer access token held per tab in `sessionStorage`. The host session cookie makes single sign-on durable across all managed apps (sign in once at the host; opening any managed app, in any tab or after every host tab is closed, produces that app's delegated child session with no re-login); it is read only by the host's authorize and logout endpoints, as the contract doc names them, and never yields an access token.
- The per-tab `sessionStorage` token contract and `credentials: 'omit'` on every client call, apart from the host GUI's same-origin auth calls (login, register, email-code verify, anonymous, bootstrap, authorize, logout and the local-host handoff exchange: `'same-origin'`, `application/json`) and the two OIDC start POSTs (`'include'`, for the `oidc_state` cookie).
- Token shape (single `aud`, `sid` carrier), refresh rotation and reuse detection, the `login_handoff` 60 s single-use PKCE semantics, the error precedence order, existence masking, and every existing route's behavior in local host mode.
- No new scripts, Makefile targets or artifacts that change testing flows; integration tests use the existing harness and ephemeral, uniquely named `postgres:16` containers per `AGENTS.md`. Never touch the shared Postgres on port 5433.
- No mfgen change is expected. A task that finds one necessary flags it in its report rather than working around it.

### Success criteria

- A managed-app-shaped mod-users instance (`AUTH_HOST_URL` set, running as a restricted role with no `SELECT` on `sessions`, `session_factors`, `session_refresh_tokens` or `auth_challenges` and no write on `mod_users`) serves requests carrying a delegated child token, including party-gated authorization and list queries, and rejects them on the next request after host logout, child logout, grant removal or credential revocation.
- One host session authorizes two different client apps with no re-authentication; each gets its own `aud`; neither token works at the other app or on the host's non-session routes.
- Every negative case in the security matrix (replayed, expired or PKCE-mismatched codes; delegation from a delegated or impersonation session; audience confusion; CORS origin rejection; cookie flags and CSRF; cascade; restricted-role liveness; client-credentials audience gate) is covered by a passing test.
- Singleton and managed mode run the same code paths, differing only by `AUTH_HOST_URL`, proven by a parity test.
- `make test`, `make lint` and the integration suites pass; docs describe the shipped behavior; the branch is ready for downstream pin bumps.

### Deployment premise

The host's GUI and API are served from one origin by a front door routing by URL path: API paths (`/v1/*`, `/healthz`, `/readyz` and the discovery endpoints) go to the API service, everything else to the GUI service, with the GUI at `/` and separate services retained. A `/gui` prefix is out of scope because users-gui routes are absolute and navigate with hard navigations. The host cookie is therefore a same-origin first-party cookie for authorize and logout (`SameSite` Lax or Strict is workable, and no credentialed CORS is needed for those two endpoints). Cookies ignore ports, so hosts or apps sharing a hostname on different ports (for example local runs on `localhost`) must not share the cookie: distinct hostnames per local run, or cookie name and `Path` scoping, per the contract doc. The front door itself is deployment infrastructure outside this repo.

### Constraints

Everything deployed is a test system and safe to reset: no backward compatibility, no data migration. Never push. No merge into main without reporting to the user. Commits end with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`. Plan and project docs never link outside the repo (the upstream contract doc is read at its in-repo submodule path).

## Current status

Phase 2 begins first. Pre-conditions:

- The manager bumps the `docs/mf-standards` submodule in this repo to the docs-mf-standards commit that merges `architecture/auth-host-design.md` (and the rewritten `managed-app-navigation.md` and `gui-app-integration.md`) before any phase-3 task starts. Phase-2 tasks benefit from it (the host-cookie storage depends on the contract doc's cookie decisions) and should be dispatched after the bump too.
- Every task worktree runs `git submodule update --init docs/mf-standards` (or `make preflight`) first; the submodule is uninitialized in fresh worktrees.
- **Security review: the manager must stamp `security_review: required` on phases 2, 3, 4 and 5** (cookie, authorize, handoff redemption, delegation, DEFINER liveness, CORS, audience gates, the PKCE client). The planner cannot set this field; it is server-written.

## Overview

Six phases (14 tasks), numbered 2 to 7 in this federated plan. Phases 2 to 5 are code phases that need security review; phase 6 is the procedure's architecture-doc review; phase 7 is release readiness.

### Phase 2 — Baseline schema and definer liveness (security review)

- [001 Baseline delegation schema and queries](./phase-02-schema-and-liveness/001-baseline-delegation-schema.md) (`sonnet-high`): `parent_session_id` and invariants, uniqueness, `app_client_origins`, host-cookie storage, sqlc queries and renames.
- [002 Definer liveness and party gate entry points](./phase-02-schema-and-liveness/002-definer-liveness-and-gate.md) (`opus-med`): DEFINER `session_liveness` with the parent clause, DEFINER owning-party gate entry points, restricted-role integration test.

Order: 001 then 002 (both edit the baseline; 002 needs the column). Not parallel.

### Phase 3 — Auth host server (security review)

- [001 Host config, discovery and remote-host route mounting](./phase-03-auth-host-server/001-host-config-discovery-remote-mounting.md) (`sonnet-high`): `AUTH_HOST_URL`, config validation, `GET /v1/auth/host`, route suppression, onboarding gate no-op.
- [002 Delegation, authorize endpoint and handoff redemption](./phase-03-auth-host-server/002-delegation-authorize-and-redemption.md) (`opus-high`): `DelegateInTx`, `POST /v1/session/authorize`, client-origin registry service, cascade, parent-live checks, child-only logout, rate limit, error cases.
- [003 Audience gates, client-credentials gate and dynamic CORS](./phase-03-auth-host-server/003-audience-gates-and-dynamic-cors.md) (`opus-med`): client audiences on session routes only, host-route refusal, client-credentials mint and use gates, dynamic CORS for client-app origins (no credentials), and the decision on followup x3It (keep the static `AllowCredentials` as is; the host cookie does not depend on it).
- [004 Host cookie for authorize and logout](./phase-03-auth-host-server/004-host-cookie.md) (`opus-med`): D1 per the contract doc; same-origin cookie, name and `Path` scoping across hosts sharing a hostname, tests for both.

Dependencies: 001 and 002 are **parallel-eligible** (001 owns `api/internal/config`, `handlers/auth` discovery and registrar gating; 002 owns the service layer and `handlers/session`; both may touch `moduleforge.module.yaml`, `api/handlers/handlers.go` and `api/openapi.yaml`, so the second to merge rebases). 003 depends on 002 (authorize and the client-origin registry). 004 depends on 002 and 003 (authorize, logout and the session-route authenticator).

### Phase 4 — Users GUI host client (security review)

- [001 GUI host client core](./phase-04-users-gui-host-client/001-gui-host-client-core.md) (`sonnet-high`): `authHostUrl`, discovery, PKCE/state remote sign-in, host-routed session calls, remote unauthenticated handling, same-origin credentials for all host GUI auth calls.
- [002 Authorize and callback pages and route helper](./phase-04-users-gui-host-client/002-authorize-and-callback-pages.md) (`sonnet-high`): `AuthorizePage`, `AuthCallbackPage`, routes, mount helper, `gui/README.md`.

Order: 001 then 002. Phase 4 needs phase 3's API shapes (it reads `api/openapi.yaml`); it can start once phase 3 has merged.

### Phase 5 — Security tests, mode parity and docs (security review for 001 and 002)

- [001 Security negative test matrix](./phase-05-security-parity-and-docs/001-security-negative-matrix.md) (`sonnet-high`).
- [002 Singleton and managed mode parity tests](./phase-05-security-parity-and-docs/002-singleton-managed-parity.md) (`sonnet-high`).
- [003 Document the auth host](./phase-05-security-parity-and-docs/003-document-auth-host.md) (`sonnet-med`): the new feature content in spec, sessions-and-tokens, README, CORS, consumer upgrade notes, D3 reversal, OKCp. It leaves the bearer-only and no-authentication-cookie passages to 004.
- [004 Reword session and cookie contract language](./phase-05-security-parity-and-docs/004-reword-session-and-cookie-contract.md) (`sonnet-med`): doc-only; rewrites every bearer-only or no-authentication-cookie passage (README, AGENTS.md, spec, architecture, sessions-and-tokens, cors, consumer notes, `gui/README.md`) to the current model, with a phrase-grep and link-chain validation. Depends on the host-cookie task (phase 3, 004) and, to avoid editing the same files concurrently, on 003.

001, 002 and 003 are **parallel-eligible** (001 and 002 add separate integration test files; 003 is docs only); 004 starts after 003 merges (it can run alongside 001 and 002 if they are still open). A defect a test task finds in phase 2 to 4 code is fixed in that test task's branch only when small and local; otherwise it is reported.

### Phase 6 — Documentation updates

- [001 Update architecture docs](./phase-06-doc-updates/001-update-architecture-docs.md) (`sonnet-high`): architect review of `docs/architecture.md`, the spec and `docs/architecture/sessions-and-tokens.md` against the shipped change. Depends on phase 5.

### Phase 7 — Release and pin readiness

- [001 Verify release and pin readiness](./phase-07-pin-readiness/001-verify-pin-readiness.md) (`sonnet-med`): full test and lint pass, facade and manifest consistency, consumer upgrade notes, own pins consistent, a scratch-copy build of a consumer against the branch, and a readiness report for the manager. Depends on phase 6.

### Tier notes

Each tier was checked one step down. The delegation task stays at `opus-high` (the densest security logic: lineage, lifetimes, gates, single-use codes, error order). The DEFINER, audience/CORS and cookie tasks are tightly scoped but subtle, so `opus-med`. Schema, config, GUI and test tasks are large but follow established patterns, so `sonnet-high`. The docs tasks (003 and the contract-language task 004) and the readiness task are survey-and-edit work, so `sonnet-med`.
