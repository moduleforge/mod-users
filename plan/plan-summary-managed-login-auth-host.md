# Plan Summary: managed-login-auth-host

## What was planned and why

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

## What shipped

### Phase 02 — Baseline Schema And Definer Liveness

1. **Baseline Delegation Schema And Queries** (`001-baseline-delegation-schema.md`, tier `sonnet-high`) — Added delegated-child session schema (parent_session_id, partial indexes, MF101 invariants), host_session_cookies digest table, app_client_origins with CHECK, sqlc queries and regenerated code, integration tests; validated on ephemeral Postgres.
   Commit `83ec338f`, merged at `782b03e1a0235dc40c71824c2f10e610c0d2c360`.

2. **Definer Liveness And Party Gate Entry Points** (`002-definer-liveness-and-gate.md`, tier `opus-med`) — session_liveness and owning_party_gate became the only SECURITY DEFINER functions (search_path pinned, comments on why and what they reveal). Liveness now ends a delegated child whose parent is revoked or expired. access_row_permitted and all helpers stay INVOKER because the gate's DEFINER core covers them. Added a Go unit test mapping parent_session_ended to 401 users.session_revoked, and a restricted login-role integration test. AGENTS.md and docs/architecture.md now name the two DEFINER functions. All integration suites, make test and make lint pass.
   Commit `ccd2a222`, merged at `efdf4e124c38f3f051fb86cc9ac55aa3e5cf17dd`.

### Phase 03 — Auth Host Server

1. **Host Config, Discovery And Remote-Host Route Mounting** (`001-host-config-discovery-remote-mounting.md`, tier `sonnet-high`) — Host config (AUTH_HOST_URL, RemoteHost accessor), verify-only remote mode, GET /v1/auth/host, remote-mode route suppression, setup-token no-op. make build.api, make test, make lint and integration suites passed. Finding VJ5p filed for principals/parties/profiles writes against mod_users.
   Commits `84c6eaaf49d909b5a4a784cf511972784780d06c`, `1623d5ea081b080cbc78b692bdeb7caa74575ab3`, `db052a25e65eede6c9a4365ccf705a7fa136da8c`, merged at `1724a510caa93dd392a7a92ee0f71195ea2d2fe1`.

2. **Delegation, Authorize Endpoint And Handoff Redemption** (`002-delegation-authorize-and-redemption.md`, tier `opus-high`) — Client-origin registry, SessionService.DelegateInTx, POST /v1/session/authorize with rate limit, handoff redemption for child sessions, revocation cascade. Decision needs user sign-off: the agent followed the contract (a wrong PKCE verifier spends the handoff code) over Requirement 5 of the task doc (a wrong verifier does not spend the code). Validation passed: build, make test, make lint, integration suites.
   Commits `fca9ffb325d5a1a6935bc47cac1bb4c9df880c86`, `93600d7a9524e1d238b1db754bde0e014dfdca77`, `44575897d9ea5a5b4b48d5f2678f8dcf68d3713b`, merged at `e229b407189b3fe447966fe6fe2c64a05ec14227`.

3. **Audience Gates, Client-Credentials Gate And Dynamic CORS** (`003-audience-gates-and-dynamic-cors.md`, tier `opus-med`) — Client-app audiences accepted only on /v1/session via requireSessionAuth; refused elsewhere. Client-credentials tokens gated at mint and on each request. Registered client origins get credential-free CORS on token, handoff and session routes only. Lookup wired via cfg-carried value and module manifest hook. x3It: static AllowCredentials kept, documented. Tests cover audience matrix, session routes, credential gates, CORS.
   Commit `f1f7e9c3`, merged at `3b245c8dba9d1756b3a1b9f0aade05844e11435d`.

4. **Host Cookie For Authorize And Logout** (`004-host-cookie.md`, tier `opus-med`) — Implemented mf_host_session host cookie per auth-host-design contract. Set on every host sign-in creating a host session, only on a host serving authorize for client apps; stored as SHA-256 digest per session. Only the authorize and logout gate reads it; that gate runs same-origin/JSON request checks on every authorize request (closes 0DuF and br9j). Cookie path answers confirmation_required until confirm true. Logout follows contract precedence and clears the cookie. RegisterSessionRoutes now authenticates its own routes; manifest drops requireSessionAuth. Unit and integration tests cover attributes, set and clear, refusals, precedence, request checks and hostname scoping.
   Commit `bf24bb01`, merged at `db994815f4a1d4da52510191d5ad1be5c5e10a36`.

### Phase 04 — Users GUI Host Client

1. **GUI Host Client Core** (`001-gui-host-client-core.md`, tier `sonnet-high`) — Task 001 GUI host client core implemented: auth-host discovery, remote sign-in with PKCE and sessionStorage state, host routing and same-origin credentials in api.ts, AuthProvider and RequireAuth remote mode. make build.gui, make lint, and gui bun test (576 pass) succeeded.
   Commit `b2ab09e8`, merged at `25f651e8ff2f99e664a5f5b06685feb39c8db5b6`.

2. **Authorize And Callback Pages And Route Helper** (`002-authorize-and-callback-pages.md`, tier `sonnet-high`) — Task 002 authorize and callback pages implemented: AuthorizePage two-step cookie confirmation with server-only redirect, AuthCallbackPage with state check and fragment scrub, routes, usersGuiPages helper, stories, README sections, tests. make build.gui, lint and 630 bun tests passed. Filed finding yIRg (StepUpDialog OIDC factor drops the authorize query) is recorded in the plan store.
   Commit `4bdb5ff0`, merged at `5fc04817fa8583b2895c881ba90b6d9ef4afc611`.

### Phase 05 — Security Tests, Mode Parity And Docs

1. **Security Negative Test Matrix** (`001-security-negative-matrix.md`, tier `sonnet-high`) — Added a ten-group security negative matrix (TestSecurityMatrix_*) covering codes, delegation sources, audience confusion, client-credentials gate, access gate, CORS, host cookie, cascade/lifetime, restricted role, and open redirect; all pass with no source change.
   Commit `bd2584d4`, merged at `c2cff2468b1603976b69153f84b58369dd1c0cd0`.

2. **Singleton And Managed Mode Parity Tests** (`002-singleton-managed-parity.md`, tier `sonnet-high`) — Managed topology, singleton parity, route surface and no-signing-key behavior tested end to end with real servers and a restricted role; static guards and GUI parity tests added; composeStack is the one composition behind every instance.
   Commit `790ef4b1`, merged at `a582d053fedf47410dfacb6a8387424de8ea312f`.

3. **Document The Auth Host** (`003-document-auth-host.md`, tier `sonnet-med`) — The auth host is documented: docs/mod-users-spec.md (key use case, data model rows, API checklist, security bullets, reworded non-goal); docs/architecture/sessions-and-tokens.md (delegated child sessions, DEFINER liveness, client-credentials audience gate, remote sign-in client contract); README.md, docs/cors.md and docs/consumer-upgrade-notes.md extended; nonce wording corrected in consumer notes and oidc-troubleshooting; GUI paragraph in docs/architecture.md corrected.
   Commit `708c526e`, merged at `4f77764d38ccdcb4854d2cc29ac59bfb4e390271`.

4. **Reword Session And Cookie Contract Language** (`004-reword-session-and-cookie-contract.md`, tier `sonnet-med`) — Session and cookie contract language reworded to the current model: bearer for business routes, host cookie read only by authorize and logout, OIDC start calls send credentials include so the browser stores oidc_state; per-tab storage and no retired-phrase wording remain in the durable docs.
   Commit `bc85fca0`, merged at `2685452ba22d7dfbe56134df70c99c6aaa691d1d`.

### Phase 06 — Documentation Updates

1. **Update Architecture Docs** (`001-update-architecture-docs.md`, tier `sonnet-high`) — Docs already covered the model in sessions-and-tokens, cors, consumer notes and README. Gaps in architecture.md filled (overview host model, D18/D25 completion, new D32-D36 decisions); one wording fix in mod-users-spec.md. Validation greps passed for the scoped words; forbidden-word hits remain in README, cors.md and consumer-upgrade-notes.md outside this task's scope.
   Commit `c5194777`, merged at `9522ae8d30b8c43830dd173ec4e76755c0acb819`.

### Phase 07 — Release And Pin Readiness

1. **Verify Release And Pin Readiness** (`001-verify-pin-readiness.md`, tier `sonnet-med`) — Verification only. Build, test, lint and the three integration suites pass, and the pins show drift only. The consumer notes already carry the required grants and regeneration guidance, so no doc change was needed. The consumer smoke build was not run.
   Commit `bae71b42`, merged at `a4b7c755`.

### Phase 08 — Remediation Round 1

1. **Revoke Public Execute On Definer Functions And Bind Gate Session To Profile Holder** (`001-narrow-definer-gate-oracle.md`, tier `opus-med`) — Revoked PUBLIC EXECUTE on session_liveness and owning_party_gate in the baseline; session_meets_party_policy session branch fails closed unless the session principal holds p_profile_id. Integration, make test and make lint pass. Addresses findings 4S9g, Mq2B, jk5G, 6fPo.
   Commit `0c6d1cf7`, merged at `5526973280cb2ac038cca80ac4243ede393add3e`.

2. **Harden Delegated Child Session Invariants And Queries** (`002-harden-delegated-child-schema.md`, tier `opus-med`) — Hardened the delegated child schema: invariant 6 refuses a revoked or expired parent and a child acr above the parent acr; CreateDelegatedSession revokes an expired child of the same (parent, app) before inserting; expired added to revoke_reason CHECK; RevokeDelegatedChildren added; live-child reads hide children of dead parents; CopySessionFactors copies only from the child's parent. Integration, lint and unit suites pass. Addresses findings zVQt, FVzZ, PXcj.
   Commit `72268a2b`, merged at `c8b310dc1a6a46779e2552a061979ffbf2be5948`.

3. **Permit Http Origins For Localhost Subdomains In Client Origin Check** (`003-allow-localhost-subdomain-origins.md`, tier `sonnet-med`) — The http origin CHECK now accepts localhost, 127.0.0.1 and anchored *.localhost subdomains with an optional port. Comments and generated sqlc output state the rule, and the test covers it. Suite and lint are green.
   Commit `f73506d6`, merged at `ddbf2e16c5a91333bdffebe60e0b798d1871ff55`.

### Phase 09 — Remediation Round 2

1. **Bind The Party Gate Credential And Session Branches To The Profile's Live Holder** (`001-bind-party-gate-to-holder-and-live-session.md`, tier `opus-med`) — session_meets_party_policy now binds both branches to the profile's holder and to liveness; validation passed; no findings filed.
   Commit `c61c5189`, merged at `5b15535504fa92fbc0e9c82b10d226237a6c6b4f`.

### Phase 10 — Remediation Round 3

1. **Test That The Party Gate Refuses Revoked And Expired Credentials** (`001-test-gate-refuses-dead-credential.md`, tier `sonnet-med`) — Added a test-only subtest showing the party gate returns true for a live authorized credential, then false once the credential is expired and once it is revoked. All validation passed.
   Commit `1cd1faae`, merged at `b49c6b78f5543d485a6c40a807382a0cd06787d7`.

### Phase 11 — Remediation Round 4

1. **Issue The Host Cookie Only On Same-Origin JSON Sign-In Requests** (`001-gate-sign-in-host-cookie-on-request-checks.md`, tier `opus-med`) — The host cookie request checks now have a single implementation, auth.PassesHostRequestChecks, in api/internal/auth/host_cookie.go. The local copy in the session gate is gone. IssuedHostCookie carries a new HostOrigin field, which the session service fills from SessionConfig.HostOrigin. SetIssuedHostCookie sets nothing when the request fails the checks, so all seven sign-in call sites are covered without changing any handler. A refused sign-in still returns its normal token response. Error precedence is unchanged. The existing host-cookie integration sign-ins now send same-origin fetch metadata. The When it is set paragraph in docs/architecture/sessions-and-tokens.md now states the sign-in checks.
   Commit `b18b2560`, merged at `ac2af2013b827633f491903d4b6a62671610f7f5`.

2. **Refuse Impersonation From Delegated Sessions And CORS For Archived Apps** (`002-refuse-delegated-impersonation-and-archived-origins.md`, tier `sonnet-high`) — Start refuses delegated children (service check plus trigger backstop). The CORS origin lookup now excludes archived apps via a new baseline SQL function and a regenerated query. Two integration tests cover both, and all validation passed.
   Commit `1df7e400`, merged at `364cf9cf2027fb38922866e5243623faa8a414d0`.

3. **Keep The Authorize Limiter Available When Its Store Is Full** (`003-authorize-limiter-full-store.md`, tier `sonnet-med`) — Removed the fail-closed refusal and the O(n) sweep from the authorize limiter. A full store now evicts the earliest-window entry in constant time, and the limit, window and capacity semantics are otherwise unchanged. The type comments describe the new behavior.
   Commit `d598ca48`, merged at `0e02c8ba476c1783398b1377743060df525d4de8`.

4. **Correct The Session Route Authentication Wiring In Architecture And Consumer Notes** (`004-session-route-authentication-docs.md`, tier `sonnet-med`) — Docs now state that /v1/session is mounted behind requireOIDCConfirmed alone and that its registrar authenticates itself (bearer and host cookie). D20 records the 403 and 429 ordering for authorize and logout.
   Commit `6fd79a61`, merged at `576e8f7b008b522eff3e4c588688443a20b6de3a`.

5. **Correct Stale Cookie Statements In The API Reference And OIDC Handler** (`005-stale-cookie-statements-in-api-reference.md`, tier `sonnet-low`) — Updated the OpenAPI Authentication paragraph to say that POST /v1/session/authorize and POST /v1/session/logout also read the mf_host_session cookie when no bearer is presented. Reworded the stateCookieName comment so it no longer claims to be the only cookie.
   Commit `eb9a660b`, merged at `f3e29554233b75809dcb86180b1615b6fffd498f`.

6. **Name Only An Available Profile In The Delegation Actor Fallback** (`006-delegation-actor-fallback.md`, tier `sonnet-med`) — gateDelegation's fallback actor is now the first available view. With none available, the returned account carries no profile and no login is observed. The change is a pointer-typed Profile on Delegation and ConfirmationAccount, plus a small helper, delegationActor, with a unit test.
   Commit `db780a47`, merged at `973d0a47c1e33929f80b8c5bab2d74d97cb2120c`.

### Phase 12 — Remediation Round 5

1. **Count Only Unarchived Apps' Origins When Deciding Host Cookie Issuance** (`001-host-cookie-issuance-ignores-archived-apps.md`, tier `sonnet-med`) — Archived-app origins no longer count toward host cookie issuance via mod_users.any_app_client_origin_is_live; integration test added; make test, lint and integration suites passed on ephemeral postgres:16.
   Commit `20e6cbe0`, merged at `950c81c60bfc3e56663cfbe7dd6d8302c689db02`.

2. **Mark The Authorize Confirmation Profile Nullable In The OpenAPI Contract** (`002-nullable-confirmation-profile.md`, tier `sonnet-low`) — AuthorizeConfirmation.account.profile is nullable in api/openapi.yaml with a description, matching the Go pointer serialization. make lint passed.
   Commit `821dc97d`, merged at `8aafb0a305500230c50549a38a5c205b073e58d2`.

### Phase 13 — Remediation Round 6

1. **Send The Host GUI Handoff Exchange With Same-Origin Credentials** (`001-handoff-same-origin-credentials.md`, tier `sonnet-med`) — auth.handoff sends same-origin credentials on same-origin calls; cross-origin and host-routed stay omit
   Commit `0c148140`, merged at `c43338e32d399b010788df7c4455a3cf920b27d2`.

2. **Preserve The Page Query In The OIDC Step-Up Return Path** (`002-step-up-return-preserves-query.md`, tier `sonnet-med`) — One-line fix in StepUpDialog to include window.location.search in the OIDC step-up return path, plus three tests; callback page unchanged
   Commit `8e5d5c08`, merged at `00b7f8479db227ba4a40fe65732752325304058d`.

### Phase 14 — Remediation Round 1

1. **Remove Secret And Unused Table Access From Client App Role Grants** (`001-least-privilege-client-app-grants.md`, tier `opus-med`) — Made the client-app database role least privilege. In remote host mode boot merges the env provider registry alone via config.MergeEnvProviders and reads no oidc_providers row, so no client secret is read. The four docs state the same grant set: EXECUTE on owning_party_gate, session_liveness and access_row_permitted, plus SELECT on oidc_config, and no access to the client-origin registry or OIDC secrets. The restricted test role drops app_client_origins and oidc_providers. New tests show a 42501 on the client_secret read and a successful remote-mode boot under that role.
   Commit `fe370f86`, merged at `3df5baf804d62c174852a1b65488fc4e11def31a`.

2. **Exercise Hostile Host And Multi-Origin Refusal In Open-Redirect Matrix** (`002-harden-open-redirect-matrix.md`, tier `sonnet-med`) — Hostile r.Host is now actually applied in the open-redirect matrix, and the multi-origin no-origin-named vector must be refused with redirect_origin named. Both mutations were confirmed to fail the test, then reverted.
   Commit `1fd2405e`, merged at `8d164482d0a9d01f54756010d5d12f3d8af54837`.

3. **State The Authorize Exclusion In README Client-Origin CORS Sentences** (`003-readme-cors-authorize-exclusion.md`, tier `sonnet-low`) — Added "except `POST /v1/session/authorize`" to the two README client-origin CORS sentences; no surprises.
   Commit `256ca5da`, merged at `3712b1ab33e584933263001b05208dc91fd96d16`.

4. **Strengthen Session Parity And Host-Mode Static Tests** (`004-harden-mode-parity-tests.md`, tier `sonnet-med`) — Parity check now compares nested member paths. The host-URL static test catches concatenated and constant-built reads. The exported-API scan asserts specific package reach. Both mutations were confirmed to fail the tests, then reverted.
   Commit `5c3367e9`, merged at `29889059beb64e7dae7934c9f9253cd63672db43`.

### Phase 15 — Remediation Round 8

1. **State That Provider-Bound Party Policy And Credential Confinement Writes Are Host-Only** (`001-document-host-only-party-policy-writes.md`, tier `sonnet-low`) — _No digest recorded for **State That Provider-Bound Party Policy And Credential Confinement Writes Are Host-Only** — its outcome is in `plan/phase-15-remediation-08/001-document-host-only-party-policy-writes.md`._
   Commit `bb20db2e`, merged at `37cafd33fb2d41f8e8d7fa75588e630c629bc438`.

2. **Reattach The routeSet Doc Comment In The Parity Test** (`002-reattach-routeset-doc-comment.md`, tier `sonnet-low`) — Comment-only move of the routeSet doc comment to sit above func routeSet in api/internal/integration/auth_host_parity_integration_test.go. No behavior change.
   Commit `f5ebd669`, merged at `bec26d12f94b41111be119426199b809da0c4ff5`.

### Phase 16 — Remediation Round 9

1. **Scope The oidc_providers Read In The Host-Only Party Write Docs** (`001-scope-oidc-providers-read-in-host-only-docs.md`, tier `sonnet-med`) — Docs-only: oidc_providers host-only write attribution corrected in three docs; denial is an unmapped 500, not 403; authorize/deauthorize do not read oidc_providers.
   Commit `512ddbd7ab6296140d0a8a0f69bb386864379f1e`, merged at `fec718627cf1c3f2f32051f75a4676c46ba8f305`.

### Phase 17 — Remediation Round 10

1. **Correct D34, D35 And D36 In The Architecture Doc** (`001-correct-auth-host-decision-records.md`, tier `sonnet-med`) — D34, D35 and D36 in docs/architecture.md now match client_cors.go and the docs; banned-wording and plan-path greps are clean.
   Commit `dc186865bc0bccd614ae75989a90e612494d8d91`, merged at `8a8cd46be8a31ecab7d1b5d746bab4d4bdc0739e`.

## Key decisions

_No `## Why this shape` section is recorded in `plan/overview.md`, so this plan's cross-task rationale was never written down. Per-task outcomes are under "What shipped" above._

## Findings

- **`sFaR`** — **Project doc is not reachable from README.md…** — promoted — ref: `sFaR` — 2026-11-30

- **`3i0j`** — **The Data model section describes the SECURIT…** — dismissed — 2026-11-30 — reason: Already planned: phase-06-doc-updates/001-update-architecture-docs.md has the architect review docs/architecture.md
  including its data model section and DEFINER entry points, and phase-05-security-parity-and-docs/003-document-auth-host.md
  adds the data model rows (sessions.parent_session_id, app_client_origins, host-cookie state) to the spec.

- **`hMdW`** — **The cascade is only partly present in this d…** — dismissed — 2026-11-30 — reason: Already planned: phase-03-auth-host-server/002-delegation-authorize-and-redemption.md states the cascade
  (requirement 7: afterRevoke revokes live delegated children with parent_revoked on every revoke path),
  refusal of delegation from a revoked or expired parent under a row lock (requirement on loading the parent),
  and parent-live checks on Refresh/Fork/Switch/step-up/Current (requirement 6). The schema-level
  defense-in-depth parts are carried by zVQt's fix.

- **`4rnf`** — **The contract (docs/mf-standards/architecture…** — promoted — ref: `4rnf` — 2026-11-30

- **`xCJp`** — **app_client_origins_origin_format accepts \`ht…** — promoted — ref: `xCJp` — 2026-11-30

- **`ro6k`** — **Decide whether the origin CHECK should also p** — dismissed — 2026-11-30 — reason: Already fixed. The question it raises was settled by allowing http for
  *.localhost hosts. model/migrations/sql/0100_baseline.sql:1142 now has
  the http branch
  '^http://(([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)*localhost|127\.0\.0\.1)(:[0-9]{1,5})?$',
  and the comment at lines 1129-1130 says http is allowed for localhost,
  127.0.0.1 and their .localhost subdomains. This landed in merge ddbf2e1
  (phase 8 task 003).

- **`4S9g`** — **Gate oracle over session ids** — dismissed — 2026-11-30 — reason: Already fixed in merge 5526973 (phase 8 task 001). Both of the finding's
  recommendations are now in place:
  (1) In model/migrations/sql/0100_baseline.sql:1993-1999, the session
  branch of session_meets_party_policy returns false unless a session
  with id p_session_id exists and its principal holds p_profile_id. The
  check joins public.profiles on holder_id = s.principal_id.
  (2) Line 2135 revokes EXECUTE on
  mod_users.owning_party_gate(BIGINT, BIGINT, BIGINT, BIGINT, BIGINT) from
  PUBLIC.
  docs/architecture.md and AGENTS.md now say composing hosts must grant
  EXECUTE per app role. Test coverage is in
  api/internal/integration/definer_liveness_integration_test.go:
  TestDefinerLiveness_RestrictedAppRole ("gate refuses a session the
  profile's holder does not own") and TestDefinerLiveness_NoExecuteRefused.
  The credential-branch gap and the gaps for revoked sessions and
  impersonation sessions are tracked separately as ykDw and UbmQ.

- **`6fPo`** — **owning_party_gate is DEFINER and keyed by in…** — dismissed — 2026-11-30 — reason: Already fixed in merge 5526973. The finding offered two fixes: record
  the enumerable-id oracle as accepted, or resolve sessions by uuid. The
  first was done, and the oracle was also narrowed:
  - The comment at model/migrations/sql/0100_baseline.sql:2071-2078 and
    the new SECURITY DEFINER bullet in docs/architecture.md describe the
    residual oracle explicitly. A caller guessing session ids learns at
    most whether a session of that profile's holder exists and meets the
    policy.
  - The holder check (lines 1993-1999) restricts the oracle to the
    holder's own sessions.
  - REVOKE EXECUTE ... FROM PUBLIC (line 2135) restricts callers to roles
    that were granted EXECUTE.
  What is left of this oracle class is the credential branch (ykDw) and
  revoked or impersonation sessions (UbmQ). Both are open in this batch.

- **`Mq2B`** — **mod_users.owning_party_gate is SECURITY DEFI…** — dismissed — 2026-11-30 — reason: Already fixed. This is the same issue as 4S9g at the same location. It
  was resolved in merge 5526973 by the two changes the finding
  recommends:
  - the holder EXISTS guard in the session branch of
    session_meets_party_policy (model/migrations/sql/0100_baseline.sql:1993-1999);
  - REVOKE EXECUTE ON FUNCTION mod_users.owning_party_gate(BIGINT, BIGINT,
    BIGINT, BIGINT, BIGINT) FROM PUBLIC immediately after the CREATE
    (line 2135).
  The host-grant contract is documented in docs/architecture.md and
  AGENTS.md. Tests: TestDefinerLiveness_RestrictedAppRole and
  TestDefinerLiveness_NoExecuteRefused.

- **`zVQt`** — **Parent-revocation is enforced only dynamical…** — dismissed — 2026-11-30 — reason: Already fixed in merge c8b310d (phase 8 task 002). Every recommendation
  is in place:
  - Invariant 6 reads the parent with FOR SHARE and raises MF101 when the
    parent is revoked or expired (model/migrations/sql/0100_baseline.sql:966-976).
  - model/queries/sessions.sql:137-145 adds RevokeDelegatedChildren :many,
    an atomic bulk revoke by parent_session_id.
  - GetLiveChildSession (lines 52-65) requires a live parent.
  - ListLiveSessionsByPrincipal (lines 79-91) excludes children whose
    parent is revoked or expired.
  Tests in api/internal/integration/delegation_schema_integration_test.go:
  the "revoked parent" and "expired parent" subtests of
  TestDelegationSchema_SessionInvariants,
  TestDelegationSchema_RevokeDelegatedChildren and
  TestDelegationSchema_LiveReadsHideChildrenOfDeadParents.

- **`jk5G`** — **The header states session_liveness and ownin…** — dismissed — 2026-11-30 — reason: Already fixed in merge 5526973. The baseline now revokes EXECUTE from
  PUBLIC right after the CREATE of each SECURITY DEFINER function:
  owning_party_gate at model/migrations/sql/0100_baseline.sql:2135 and
  session_liveness at line 2324.
  The header comment (lines 27-41) was corrected. It now states the
  REVOKE, says the file issues no GRANT, and gives the host's grant
  duty. AGENTS.md and docs/architecture.md state the same contract.
  TestDefinerLiveness_NoExecuteRefused in
  api/internal/integration/definer_liveness_integration_test.go pins the
  posture: a role with USAGE but no EXECUTE gets SQLSTATE 42501 on both
  functions.
  The finding's side note about the local goose role being a superuser is
  outside its recommendation and is defense in depth only. It is not
  carried forward.

- **`FVzZ`** — **A delegated child's assurance is caller-supp…** — dismissed — 2026-11-30 — reason: Already fixed in merge c8b310d. Both recommendations are in place:
  - Invariant 6 raises MF101 when NEW.acr > v_parent.acr
    (model/migrations/sql/0100_baseline.sql:997-1000).
  - CopySessionFactors (model/queries/sessions.sql:188-203) copies
    nothing unless the child's parent_session_id is the source session.
    The query uses the EXISTS guard the finding gives.
  Tests: the "child acr above parent" subtest of
  TestDelegationSchema_SessionInvariants, and the mismatched-parent case
  in TestDelegationSchema_FactorCopyAndHostCookie (expects 0 rows) in
  api/internal/integration/delegation_schema_integration_test.go.

- **`HAqf`** — **app_client_origins_origin_format permits htt…** — dismissed — 2026-11-30 — reason: Already fixed in merge ddbf2e1 (phase 8 task 003). The
  app_client_origins_origin_format CHECK
  (model/migrations/sql/0100_baseline.sql:1142) now accepts http for
  localhost, 127.0.0.1 and DNS-label subdomains of .localhost, with an
  optional port. The comment at lines 1129-1130 matches, and
  model/queries/app_client_origins.sql was updated as well.
  TestDelegationSchema_OriginCheck
  (api/internal/integration/delegation_schema_integration_test.go:382-405)
  accepts http://app.localhost:3200 and http://a.b.localhost. It rejects
  http://evil.example, http://localhost.evil.com, uppercase hosts,
  trailing slashes and malformed labels.

- **`PXcj`** — **sessions_live_child_per_app_uq is unique ove…** — dismissed — 2026-11-30 — reason: Already fixed in merge c8b310d. CreateDelegatedSession
  (model/queries/sessions.sql:21-50) now runs an expired_children CTE in
  the same statement, before the insert. The CTE revokes, with reason
  'expired', any unrevoked child of the same (parent, app) whose
  expires_at has passed, so that child stops holding the
  sessions_live_child_per_app_uq slot.
  The behavior is documented in the query comment and in the sessions
  table comment (0100_baseline.sql:824-827).
  TestDelegationSchema_ReopenAfterChildExpired
  (delegation_schema_integration_test.go:252) covers re-opening an app
  after its child expired while the parent was still live.

- **`tBXC`** — **api/server/CLAUDE.md unreachable from README** — promoted — ref: `tBXC` — 2026-11-30

- **`ykDw`** — **In mod_users.session_meets_party_policy the…** — dismissed — 2026-11-30 — reason: Already fixed, confirmed by reading the code. In
  model/migrations/sql/0100_baseline.sql lines 2044-2062, the credential
  branch of mod_users.session_meets_party_policy selects the credential
  only when c.revoked_at IS NULL, (c.expires_at IS NULL OR c.expires_at > now()),
  and EXISTS (SELECT 1 FROM public.profiles p WHERE p.entity_id = p_profile_id
  AND p.holder_id = c.principal_id). Any other credential reaches IF NOT FOUND
  THEN RETURN false, so it fails closed. The integration test
  api/internal/integration/definer_liveness_integration_test.go lines 350-360
  checks that another principal's credential returns false and the holder's
  own credential returns true.

- **`UbmQ`** — **The new holder check in session_meets_party_…** — dismissed — 2026-11-30 — reason: Already fixed, confirmed by reading the code. In
  model/migrations/sql/0100_baseline.sql lines 2006-2018, the session-branch
  guard joins profiles on holder_id = s.principal_id with
  p.entity_id = p_profile_id. It also requires s.revoked_at IS NULL AND
  s.expires_at > now(), and s.impersonated_profile_id = p_profile_id for an
  impersonation. The parent session (COALESCE(impersonator_session_id,
  parent_session_id)) must be unrevoked and unexpired, and a missing parent
  row fails through its NULL expires_at. Every failure returns false. The
  tests at definer_liveness_integration_test.go lines 362-419 cover revoked
  and expired sessions, an impersonation asked about a different profile,
  a revoked impersonator session, and a delegated child of a revoked
  parent.

- **`81oW`** — **The credential-branch expiry clause (c.expir…** — fixed — ref: `phase-10-remediation-03/001-test-gate-refuses-dead-credential.md` — 2026-11-30

- **`0DuF`** — **Authorize request checks not enforced** — dismissed — 2026-12-01 — reason: Already fixed by phase-03 task 004. api/internal/handlers/session/host_session.go:84-88 runs
  passesHostRequestChecks on every authorize request (gateAuthorize), before any bearer or cookie
  authentication, and answers 403 forbidden. The checks are: Sec-Fetch-Site same-origin, or
  Origin equal to HostOrigin with absent or null Origin failing, plus application/json
  (host_session.go:128-145). HostOrigin is derived from GUI_BASE_URL
  (api/internal/service/session_service.go:108). Tests cover bearer cross-site, same-site,
  text/plain, and no fetch metadata or Origin (host_session_test.go:113-118), plus null Origin,
  repeated header and non-JSON (host_session_test.go:23-38).

- **`Lu6k`** — **DECISION NEEDED (user): one verifier attempt** — promoted — ref: `Lu6k` — 2026-12-01

- **`br9j`** — **Ensure the host-cookie task applies Sec-Fetch** — dismissed — 2026-12-01 — reason: Already fixed. host_session.go:84-88 applies the Sec-Fetch-Site/Origin/JSON checks to every
  authorize request, including the bearer path. The test cases "authorize cross-site with a
  bearer", "authorize same-site with a bearer", "authorize form post with a bearer" and
  "authorize with no fetch metadata or Origin" (api/internal/handlers/session/host_session_test.go:113-117)
  each answer 403.

- **`LEga`** — **Resolve followup x3It: static AllowCredential** — dismissed — 2026-12-01 — reason: Already planned: phase-05-security-parity-and-docs/003-document-auth-host.md. Requirement 4
  directs docs/cors.md to "Record the decision on the static AllowCredentials policy as the CORS
  task shipped it" and to state that the dynamic policy sends no credentials and that the host
  cookie needs no credentialed CORS.

- **`AlL4`** — **Docs task must update docs/cors.md for the dy** — dismissed — 2026-12-01 — reason: Already planned: phase-05-security-parity-and-docs/003-document-auth-host.md. Requirement 4
  documents in docs/cors.md the dynamic client-origin policy on the token, handoff and session
  routes, without credentials, alongside the unchanged static policy.

- **`nwk4`** — **Consumers need mfgen regeneration to pick up** — dismissed — 2026-12-01 — reason: Already planned: phase-07-pin-readiness/001-verify-pin-readiness.md. Requirement 4 builds a
  scratch copy of a consumer against the branch "run mfgen generation ... and go build ./..."
  and reports whether the generated composition root builds. Requirement 2 checks that every
  manifest constructor and register symbol resolves through the facade. Requirement 7 gives
  consumers the "make pins.update and mfgen generate" instruction.

- **`mnBk`** — **Findings 0DuF and br9j (request checks on aut** — dismissed — 2026-12-01 — reason: Already fixed. This note said that the 0DuF/br9j request checks belonged to task 004, and
  task 004 shipped them: host_session.go:84-88 (checks before authentication on every authorize
  request) with tests at host_session_test.go:113-118 and :23-38.

- **`gLET`** — **Unchanged: OIDC step-up start uses credential** — dismissed — 2026-12-01 — reason: Already planned: phase-04-users-gui-host-client/001-gui-host-client-core.md. Requirement 3
  settles the decision: the two OIDC start POSTs keep `credentials: 'include'` and "are not used
  against a remote host (OIDC step-up from a client app is unsupported unless the contract doc
  defines it; surface a clear error)". A client SPA therefore never depends on the cross-origin
  oidc_state cookie.

- **`NvSO`** — **Host GUI credentials mode** — promoted — ref: `NvSO` — 2026-12-01

- **`Uael`** — **If the manifest change is to be checked, rege** — dismissed — 2026-12-01 — reason: Already planned: phase-07-pin-readiness/001-verify-pin-readiness.md. Requirement 4 runs mfgen
  generation against a scratch copy of a consumer and builds the generated composition root,
  which checks the manifest change (requireSessionAuth removed, service authenticator on
  sessionHandler) this item asks to verify. Its NvSO and plVm notes are evaluated under those ids.

- **`uX5l`** — **Key decision D18 is now partly false. It sta…** — dismissed — 2026-12-01 — reason: Already planned: phase-06-doc-updates/001-update-architecture-docs.md explicitly directs it to
  "revise D18 and D25 where they now read incompletely" alongside adding a decision for dynamic
  CORS. The cors.md:9 sentence is covered by
  phase-05-security-parity-and-docs/003-document-auth-host.md Requirement 4, which rewrites
  docs/cors.md for the dynamic client-origin policy.

- **`2iUt`** — **sessionLive issues a separate GetSessionByID…** — promoted — ref: `2iUt` — 2026-12-01

- **`ymhW`** — **isHostAudienceSession loads all origin rows…** — promoted — ref: `ymhW` — 2026-12-01

- **`Gmka`** — **The revocation cascade calls RevokeDelegated…** — promoted — ref: `Gmka` — 2026-12-01

- **`VJ5p`** — **Business routes write mod_users in client app** — promoted — ref: `VJ5p` — 2026-12-01

- **`PzYU`** — **Child token lands by chain, not parent** — promoted — ref: `PzYU` — 2026-12-01

- **`plVm`** — **Authorize 401 error code** — promoted — ref: `plVm` — 2026-12-01

- **`eVOk`** — **Impersonation start from delegated child** — dismissed — 2026-12-01 — reason: Already fixed by merge 364cf9cf (phase-11 task 002). api/internal/service/impersonation.go:184
  now refuses with ErrImpersonationNotAllowed when the caller's session has
  ImpersonatorSessionID or ParentSessionID set. The sessions invariant trigger in
  model/migrations/sql/0100_baseline.sql raises MF101 when impersonator_session_id names a
  session with parent_session_id set ("is a delegated child and cannot start an impersonation").
  Integration test: TestImpersonation_DelegatedChildCannotStart
  (api/internal/integration/refusals_integration_test.go:23). docs/architecture.md MF101 bullet updated.

- **`RcYc`** — **The /v1/session authentication wiring is des…** — dismissed — 2026-12-01 — reason: Already fixed by merge 576e8f7b (phase-11 task 004). docs/architecture.md:126 now says
  /v1/session lists requireOIDCConfirmed alone and RegisterSessionRoutes authenticates its own
  routes (bearer through auth.NewRequireSessionAuth, authorize/logout through the host cookie gate),
  and the facade-test sentence says it does not exercise the session registrar's own authentication.
  docs/consumer-upgrade-notes.md:106 now tells a hand-wired host to mount no authentication
  middleware on /v1/session, and :267 says /v1/session lists requireOIDCConfirmed alone.

- **`SWjE`** — **The Authentication section still says 'no ro…** — dismissed — 2026-12-01 — reason: Already fixed by merge f3e29554 (phase-11 task 005). The Authentication section of
  api/openapi.yaml (lines 10-18) now says business routes are bearer-only and that
  POST /v1/session/authorize and POST /v1/session/logout also read the mf_host_session cookie
  when no bearer is presented; "no route reads an authentication cookie" is gone.

- **`mJGZ`** — **The stateCookieName comment says oidc_state…** — dismissed — 2026-12-01 — reason: Already fixed by merge f3e29554 (phase-11 task 005). The stateCookieName comment in
  api/internal/handlers/auth/oidc.go:33-34 now reads "carries the signed state token between
  /start and /callback of the OIDC flow"; the "only cookie the module sets" claim is removed.

- **`gBar`** — **When the landing chain and the acting profil…** — dismissed — 2026-12-01 — reason: Already fixed by merge 973d0a47 (phase-11 task 006). gateDelegation in
  api/internal/service/delegation.go now calls delegationActor(landed, views), which returns the
  landed profile, else the first available view, else nil; Delegation.Profile and the
  confirmation's Profile are *ProfileView, and no login observation is written when the actor
  is nil. Unit test TestDelegationActor (api/internal/service/delegation_test.go:150). The
  resulting nullable profile on the wire is a new contract gap, tracked separately as cc17.

- **`MibU`** — **When the limiter is full of open windows, ea…** — dismissed — 2026-12-01 — reason: Already fixed by merge 0e02c8ba (phase-11 task 003). api/internal/service/authorize_limit.go
  replaced the O(n) sweep with a container/list ordered by window start: a full store evicts
  the front (earliest) entry in constant time (allow, lines 52-75); no sweep runs under the
  mutex. Covered by TestSessionLimiter (api/internal/service/delegation_test.go:13).

- **`YTcj`** — **Key decision D20 changed without being amend…** — dismissed — 2026-12-01 — reason: Already fixed by merge 576e8f7b (phase-11 task 004). D20 in docs/architecture.md:329 choice (1)
  now excepts /v1/session, "whose registrar authenticates itself because authorize and logout also
  accept the host cookie", and choice (3) records that authorize, and logout with the host cookie,
  answer 403 from the request checks before any bearer is verified and that authorize answers 429
  after 400 and before its 403 refusals, linking The host cookie in sessions-and-tokens.md.

- **`eETZ`** — **Sign-in routes set host cookie w/o CSRF check** — dismissed — 2026-12-01 — reason: Already fixed by merge ac2af201 (phase-11 task 001). SetIssuedHostCookie
  (api/internal/auth/host_cookie.go:95-100) now sets nothing unless
  PassesHostRequestChecks(r, c.HostOrigin) holds (lines 123-143: Sec-Fetch-Site exactly
  same-origin, or Origin equal to the host origin with absent/null/empty failing, repeated headers
  failing, and Content-Type application/json). Every sign-in setter (login.go:52, register.go:140,
  emailcode.go:96, anonymous.go:73/:101, token.go:137, bootstrap.go:143) goes through it; the
  session gate shares the same function (host_session.go:80). The service now carries HostOrigin
  on the issued cookie (api/internal/service/host_cookie.go). Tests in host_cookie_test.go and
  api/internal/integration/host_cookie_integration_test.go; sessions-and-tokens.md:218 documents it.

- **`0FYF`** — **CORS probe admits archived apps' origins** — dismissed — 2026-12-01 — reason: Already fixed by merge 364cf9cf (phase-11 task 002). AppClientOriginExists
  (model/queries/app_client_origins.sql:23-26) now calls mod_users.app_client_origin_is_live,
  defined in model/migrations/sql/0100_baseline.sql:1183-1197 as an EXISTS join of
  app_client_origins to public.entities with archived_at IS NULL; NewClientOriginLookup
  (api/internal/server/client_cors.go) uses it. Integration test
  TestClientOriginCORS_ArchivedAppGetsNoHeaders (refusals_integration_test.go:64). The sibling
  predicate AnyAppClientOriginRegistered still counts archived apps; that is lk0f.

- **`Bf3a`** — **Authorize limiter refuses all when table full** — dismissed — 2026-12-01 — reason: Already fixed by merge 0e02c8ba (phase-11 task 003). sessionLimiter.allow
  (api/internal/service/authorize_limit.go:52-75) no longer refuses a new session when full: it
  evicts the entry with the earliest window start and admits the new one, so a flood of guest
  sessions can no longer deny authorize to everyone (it can at most reset evicted sessions'
  counters, as the type comment states). Covered by TestSessionLimiter
  (api/internal/service/delegation_test.go:13).

- **`DGrm`** — **Document sibling EXECUTE grants on definers** — dismissed — 2026-12-01 — reason: Already planned: phase-05/003-document-auth-host requirement 5 makes docs/consumer-upgrade-notes.md
  state that sibling hosts (app-mfmanager, app-mftodo) need explicit EXECUTE grants on
  mod_users.owning_party_gate, mod_users.session_liveness and mod_users.access_row_permitted (all
  REVOKEd from PUBLIC), in the consumer notes and the auth-host docs; phase-07/001-verify-pin-readiness
  requirement 5 checks exactly that statement. The task amendment the finding asks for is in place.

- **`oZFM`** — **Orphan doc api/server/CLAUDE.md** — promoted — ref: `oZFM` — 2026-12-01

- **`lk0f`** — **AnyAppClientOriginRegistered (the predicate…** — fixed — ref: `phase-12-remediation-05/001-host-cookie-issuance-ignores-archived-apps.md` — 2026-12-01

- **`cc17`** — **The AuthorizeConfirmation schema lists accou…** — fixed — ref: `phase-12-remediation-05/002-nullable-confirmation-profile.md` — 2026-12-01

- **`9sVr`** — **auth-host-design CORS wording: unarchived** — promoted — ref: `9sVr` — 2026-12-01

- **`Xb4H`** — **Project Markdown doc api/server/CLAUDE.md is…** — promoted — ref: `Xb4H` — 2026-12-01

- **`tUel`** — **Unverified: gui/src/lib/remote-sign-in.ts rep** — dismissed — 2026-12-01 — reason: Stale. The concern was only that the task agent never read
  gui/src/lib/remote-sign-in.ts back after it changed on disk. The file is now
  committed in b2ab09e8 ("implement phase-04 task-001: gui host client core") with
  no uncommitted changes. It is 141 lines and exports the expected surface
  (AUTOMATIC_SIGN_IN_WINDOW_MS, SIGN_IN_LOOP_CODE, SIGN_IN_UNAVAILABLE_CODE,
  SignInOptions, SignInResult, buildAuthorizeUrl, startRemoteSignIn, signIn), and
  remote-sign-in.test.ts sits beside it. The phase review's correctness lens read
  it and reported it coherent and complete, so the verification the item asked for
  has been done.

- **`d9Fj`** — **api/server/CLAUDE.md is not reachable from R…** — promoted — ref: `d9Fj` — 2026-12-01

- **`GFA7`** — **The authorize redirect is server-supplied on…** — promoted — ref: `GFA7` — 2026-12-01

- **`EIX7`** — **Decision needed for the OIDC-return flow: the** — dismissed — 2026-12-01 — reason: Already fixed by merge c43338e3 (phase-13 task 001): gui/src/lib/api.ts:1534-1539 auth.handoff now passes sameOriginCredentials: true, so the host GUI's same-origin OIDC handoff stores mf_host_session; gui/src/lib/api-host.test.ts:227 lists auth.handoff in SAME_ORIGIN and :252 asserts a host-routed remote handoff omits credentials. The decision the item asked for was taken (same-origin on the host GUI); the stale "stays omit" wording in phase-5 docs and the overview is the manager's separate amendment.

- **`yIRg`** — **StepUpDialog OIDC return drops query** — dismissed — 2026-12-01 — reason: Already fixed by merge 00b7f847 (phase-13 task 002): gui/src/components/step-up-dialog.tsx:212-215 builds the return path as window.location.pathname + window.location.search and passes it only when isSafeReturnPath holds; step-up-dialog.test.tsx:170 covers the /auth/authorize?client_id=...&state=s case.

- **`p43r`** — **auth.handoff does not set sameOriginCredenti…** — dismissed — 2026-12-01 — reason: Already fixed by merge c43338e3: gui/src/lib/api.ts:1538 sets sameOriginCredentials: true on auth.handoff; the RequestOptions (api.ts:234) and createUsersClient (api.ts:1338) comments name handoff among the same-origin calls; api-host.test.ts:227 moves auth.handoff to SAME_ORIGIN and :252 keeps the remote-mode omit assertion.

- **`cEE1`** — **api.auth.handoff (POST /v1/auth/handoff) doe…** — dismissed — 2026-12-01 — reason: Already fixed, with plain evidence, by merge c43338e3: gui/src/lib/api.ts:1534-1539 auth.handoff passes sameOriginCredentials: true; the execute() guard is unchanged so a host-routed or cross-origin handoff stays omit, asserted by api-host.test.ts:252 ("remote mode: a handoff routed to the host omits credentials"); local mode is in the SAME_ORIGIN list at api-host.test.ts:227. Security classification kept.

- **`4S0Z`** — **docs/architecture/sessions-and-tokens.md (Th…** — dismissed — 2026-12-01 — reason: Already fixed by merge c43338e3: auth.handoff now passes sameOriginCredentials: true (gui/src/lib/api.ts:1538), matching docs/architecture/sessions-and-tokens.md; tests at gui/src/lib/api-host.test.ts:227 (local same-origin) and :252 (remote omit).

- **`3Eog`** — **startProvider passes only window.location.pa…** — dismissed — 2026-12-01 — reason: Already fixed by merge 00b7f847: gui/src/components/step-up-dialog.tsx:212-215 passes pathname + search, gated by isSafeReturnPath, else undefined; covered by step-up-dialog.test.tsx:170 and the task's authorize-page and oidc-callback-page tests.

- **`LQIN`** — **Finding yIRg confirmed. startProvider passes…** — dismissed — 2026-12-01 — reason: Already fixed, with plain evidence, by merge 00b7f847: gui/src/components/step-up-dialog.tsx:212-215 returns to pathname + search, still validated by isSafeReturnPath (site-relative only), and step-up-dialog.test.tsx:170 asserts the full authorize path-plus-query is passed to session.stepUp.startOidc. Security classification kept (fail-closed auth-flow break, now resolved).

- **`eOsD`** — **Project doc api/server/CLAUDE.md is tracked…** — dismissed — 2026-12-01 — reason: Duplicate of durable backlog item DPZi ("Orphan: api/server/CLAUDE.md is not reachable", /Users/zane/playground/moduleforge/mod-users/plan/followups.yaml:896), which tracks this exact file. The orphan is pre-existing and outside this plan: api/server/CLAUDE.md (an empty claude-mem-context stub) was last changed in 17bc64ee (2026-06-25), an ancestor of diff_base ceb0a525, and is untouched by this plan. Earlier plans dismissed the same finding as a duplicate of DPZi. Not in this batch, so if the manager requires an in-batch duplicate, promote is the fallback, but filing it would duplicate DPZi.

- **`q41o`** — **ProfileRemedy.startProviderStepUp still buil…** — promoted — ref: `q41o` — 2026-12-01

- **`SHsm`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-action-required-response.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`Mj2F`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-building-common-doc.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`XQ6k`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-error-precedence-foundation.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`tSmw`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-gui-peer-imports.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`nK7k`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-gui-spacing-tokens.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`qGLH`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-managed-login-auth-host.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`3p5j`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-manifest-emission-hardening.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`nOqR`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-manifest-verbatim-field-validation.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`cmjW`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-mf-standards-update-and-sync.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`A1mM`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-mfgen-followon-hardening.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`UHmL`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-migrate-moduleforge.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`l7Lj`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-module-schema-ownership.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`SO33`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-option-arg-optionality.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`uiZG`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-response-error-shape.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`wQwk`** — **Nested plan-summary doc under docs/mf-standa…** — dismissed — 2026-12-01 — reason: Not actionable in this repo or plan: docs/mf-standards/plan/plan-summary-submodule-propagation.md lives inside the docs/mf-standards git submodule (gitlink 160000), pinned at 4ce3e3dd2b55 both at diff_base ceb0a525 and at HEAD, so it pre-exists and this plan did not touch it. It is the docs-mf-standards repo's own plan-directory summary; mod-users cannot edit submodule content, and plan/ summaries are not durable project docs that need README reachability. Any change belongs upstream, or in the reachability check excluding submodule and nested plan/ paths.

- **`tEOc`** — **Pre-existing golangci-lint issues under the i** — promoted — ref: `tEOc` — 2026-12-01

- **`ldCf`** — **docs/mf-standards is an uninitialized submodu** — dismissed — 2026-12-01 — reason: Stale. docs/mf-standards is initialized in the plan worktree at pin 4ce3e3d, and
  docs/mf-standards/architecture/auth-host-design.md exists there, so the links
  resolve. The item came from an uninitialized task worktree, and the main checkout's
  older pin is only a pin-ordering difference that disappears when the branch merges.
  Pin SHAs are never hand-edited.

- **`AiQ2`** — **The host MFManager must pin its own AUTH_ACCE** — dismissed — 2026-12-01 — reason: Not actionable. The plan scopes this as a documented host obligation only: overview
  "What must change" item 3 says "plus the documented requirement that MFManager pins
  its own list". README.md:56 and docs/consumer-upgrade-notes.md:155 state it
  accurately as an obligation, and only the client-app side is claimed as
  startup-enforced. Enforcing it belongs to the composing host (app-mfmanager), not
  to this repo.

- **`QKvS`** — **No followups were filed or fixed.** — dismissed — 2026-12-01 — reason: Not actionable. The text "No followups were filed or fixed." is a task runner's
  empty-result line captured as an item. It names no file, issue or decision, so no
  change could resolve it.

- **`5laG`** — **TestSecurityMatrix_OpenRedirect sends a host…** — dismissed — 2026-12-01 — reason: Duplicate of ZV8V. Both report that the open-redirect "hostile headers" set puts
  "Host" in the header map, which hostCall applies with req.Header.Set, so r.Host is
  never hostile (auth_host_security_integration_test.go:886). ZV8V is the kept item
  and is fixed in the open-redirect test spec.

- **`0HQ7`** — **api/server/CLAUDE.md is the only project doc…** — dismissed — 2026-12-01 — reason: Not actionable in this plan. This phase did not cause it, and it is already tracked
  in the project's durable backlog: plan/followups.yaml lines 371, 853 and 896 record
  the same api/server/CLAUDE.md orphan. The file holds only an empty
  claude-mem-context block. Promoting it again would only add a duplicate backlog
  entry.

- **`URfA`** — **The spec says a client app's session is "a d…** — promoted — ref: `URfA` — 2026-12-01

- **`Yfxp`** — **ExchangeHandoff (api/internal/service/sessio…** — promoted — ref: `Yfxp` — 2026-12-01

- **`U6fN`** — **Baseline vs binding decision: the binding dec** — dismissed — 2026-12-01 — reason: Already fixed. The docs now describe the actual baseline and say plainly that
  access_row_permitted is precautionary and not revoked from PUBLIC:
  docs/architecture.md:71 ("mod_users.access_row_permitted keeps EXECUTE for
  PUBLIC, so its grant is precautionary"), docs/architecture/sessions-and-tokens.md:112,
  docs/consumer-upgrade-notes.md:156, and README.md:66 ("the last a precautionary
  grant, since PUBLIC keeps EXECUTE on it"). The docs and the baseline no longer
  disagree. The baseline's own comment already treats the wrapper grant as harmless,
  so no baseline change is needed. Nothing remains.

- **`KR4f`** — **README.md:66, docs/architecture/sessions-and…** — dismissed — 2026-12-01 — reason: Already fixed. The client-app grant sentences no longer require SELECT on
  app_client_origins. README.md:66, docs/architecture/sessions-and-tokens.md:112
  and docs/consumer-upgrade-notes.md:156 now say the role "needs no access to the
  client-origin registry" and "decides its audience without
  mod_users.app_client_origins". The "audience classification reads the registry"
  clause is gone.

- **`12Fo`** — **The new docs make table-level SELECT on mod_…** — dismissed — 2026-12-01 — reason: Already fixed, with plain evidence. In remote host mode the boot path no longer
  reads oidc_providers. See api/cmd/server/main.go:113-117 (config.MergeEnvProviders)
  and api/internal/handlers/oidc_config.go:170-172 (mergedProviders returns
  MergeEnvProviders on a client app). The documented grant set has no oidc_providers
  grant (README.md:66, docs/architecture.md:71, sessions-and-tokens.md:112,
  consumer-upgrade-notes.md:156). appRoleTables in
  api/internal/integration/definer_liveness_integration_test.go:94-98 drops it, and
  api/internal/integration/auth_host_security_integration_test.go:794-801 asserts
  42501 on SELECT client_secret FROM mod_users.oidc_providers and on
  app_client_origins. The phase review's security lens confirmed the grant docs
  match the baseline.

- **`Sg8t`** — **For the multi-origin app with no redirect_or…** — dismissed — 2026-12-01 — reason: Already fixed. In api/internal/integration/auth_host_security_integration_test.go,
  the "multi-origin app, no origin named" vector (line 904) is in the refuse set
  (line 912). A 200 fails it ("accepted, want a refusal naming redirect_origin",
  line 928), and so does a refusal that does not name redirect_origin (line 931).

- **`wKR9`** — **The singleton-vs-managed session-route parit…** — dismissed — 2026-12-01 — reason: Already fixed. The GET /v1/session parity in
  api/internal/integration/auth_host_parity_integration_test.go:423 now compares
  shapePaths output. shapePaths (lines 490-509) recurses through nested objects and
  arrays, so a difference in nested shape between modes fails the parity check.

- **`uLtk`** — **TestAuthHostURLIsReadOnlyInConfig only finds…** — dismissed — 2026-12-01 — reason: Already fixed. api/internal/config/host_mode_static_test.go resolves *ast.BinaryExpr
  concatenations and named constants (lines 101, 164, 195). The exported-API scan
  asserts that it reached api/internal/server, api/internal/config and model/db
  (line 271), which replaces the bare count floor.

- **`3HSU`** — **The grants discussion in architecture.md (th…** — dismissed — 2026-12-01 — reason: Already fixed. The SECURITY DEFINER bullet at docs/architecture.md:71 now lists the
  full client-app grant set, including SELECT on mod_users.oidc_config. It states that
  the two DEFINER functions are revoked from PUBLIC and fail without the grant, and
  that the access_row_permitted grant is precautionary. The oidc_providers SELECT is
  deliberately absent because the code no longer needs it (see 12Fo).

- **`peqg`** — **README.md:62 says registered client origins…** — dismissed — 2026-12-01 — reason: Already fixed. The client-origin CORS sentences at README.md:62 and README.md:66
  now end with "except POST /v1/session/authorize", which matches docs/cors.md.

- **`ZV8V`** — **The open-redirect "hostile headers" set incl…** — dismissed — 2026-12-01 — reason: Already fixed, with plain evidence. hostCall now maps a "Host" header key to
  req.Host (api/internal/integration/host_cookie_integration_test.go:40-53). The
  hostile-headers set in auth_host_security_integration_test.go:915 passes
  "Host": "evil.example.test", so the test now exercises a hostile r.Host. The task
  report records that a mutation building redirect_url from r.Host made the test fail.

- **`Ayah`** — **Doc is not reachable from README.md via Mark…** — dismissed — 2026-12-01 — reason: Not actionable as a reachability gap. api/server/CLAUDE.md is a 43-byte,
  auto-generated agent-memory stub (an empty <claude-mem-context> block). It is not
  project documentation, and linking it from README.md or AGENTS.md would add nothing
  a reader can use. It is an agent-instruction file that is intentionally unlinked,
  which is one of the outcomes the finding's own recommendation accepts. It predates
  this plan (commit 17bc64ee) and this phase did not change it.

- **`ubVz`** — **15 plan-summary-*.md files under docs/mf-sta…** — dismissed — 2026-12-01 — reason: Not actionable in this project. docs/mf-standards is a git submodule (.gitmodules;
  gitlink 160000 4ce3e3dd) synced from the docs-mf-standards repo. Its plan/*.md files
  and docs/mf-standards/README.md cannot be edited from mod-users; any linking change
  belongs upstream. This phase did not change these files, and they are unrelated to
  this plan's goals.

- **`S9IT`** — **The new shapePaths function was inserted bet…** — fixed — ref: `phase-15-remediation-08/002-reattach-routeset-doc-comment.md` — 2026-12-01

- **`9db1`** — **The party-policy routes (PartiesHandler take…** — fixed — ref: `phase-15-remediation-08/001-document-host-only-party-policy-writes.md` — 2026-12-01

- **`cDAw`** — **The sentence says the party policy writes an…** — dismissed — 2026-12-01 — reason: Duplicate of XBbL: the same overbroad "read mod_users.oidc_providers"
  clause in the same sentence of docs/architecture.md (line 71 in the source
  file). Its optional "provider-bound" qualifier is covered by XBbL's spec
  requirement 1.

- **`XBbL`** — **The added sentence says the party credential…** — fixed — ref: `phase-16-remediation-09/001-scope-oidc-providers-read-in-host-only-docs.md` — 2026-12-01

- **`wElF`** — **Not reachable from README.md through relativ…** — promoted — ref: `wElF` — 2026-12-01

- **`00fx`** — **pre-existing: "...an acting profile that is…** — promoted — ref: `00fx` — 2026-12-01

- **`dtbY`** — **pre-existing: "A local-mode deployment is un…** — promoted — ref: `dtbY` — 2026-12-01

- **`WWqu`** — **pre-existing: "...the handlers no longer sig…** — promoted — ref: `WWqu` — 2026-12-01

- **`fVSY`** — **pre-existing: "Previously an unset value pro…** — promoted — ref: `fVSY` — 2026-12-01

- **`oWCm`** — **pre-existing: "...completeHandoff(code) repl…** — promoted — ref: `oWCm` — 2026-12-01

- **`d4tC`** — **pre-existing: "useAuth().emailVerified repla…** — promoted — ref: `d4tC` — 2026-12-01

- **`vgl2`** — **pre-existing: "Previously, OIDC issuer disco…** — promoted — ref: `vgl2` — 2026-12-01

- **`06c1`** — **pre-existing: "Documented exception: with ne…** — promoted — ref: `06c1` — 2026-12-01

- **`DyDL`** — **pre-existing: "GET /v1/auth/oidc/{provider}/…** — promoted — ref: `DyDL` — 2026-12-01

- **`hVH9`** — **pre-existing: "ErrSSHKeyNotAuthorized ... re…** — promoted — ref: `hVH9` — 2026-12-01

- **`3XLJ`** — **pre-existing: "(this replaces the auth_jwt_s…** — promoted — ref: `3XLJ` — 2026-12-01

- **`Yll9`** — **pre-existing: "resolveOrAnonymous (replaces…** — promoted — ref: `Yll9` — 2026-12-01

- **`aZZw`** — **pre-existing: "registering first no longer g…** — promoted — ref: `aZZw` — 2026-12-01

- **`4Br7`** — **pre-existing: "...the host's setup.ApplyFunc…** — promoted — ref: `4Br7` — 2026-12-01

- **`AJNR`** — **pre-existing: "...the entities_no_system_act…** — promoted — ref: `AJNR` — 2026-12-01

- **`87f1`** — **pre-existing: "Replaces the former administr…** — promoted — ref: `87f1` — 2026-12-01

- **`bL7f`** — **pre-existing: "...so mod-core's authz.Author…** — promoted — ref: `bL7f` — 2026-12-01

- **`o4d6`** — **pre-existing: "with one deliberate exception…** — promoted — ref: `o4d6` — 2026-12-01

- **`7hrM`** — **pre-existing: "One exception to the numberin…** — promoted — ref: `7hrM` — 2026-12-01

- **`rIwl`** — **pre-existing: "This replaces the earlier mix…** — promoted — ref: `rIwl` — 2026-12-01

- **`Mbzp`** — **pre-existing: "...AUTH_REQUIRE_STEP_UP no lo…** — promoted — ref: `Mbzp` — 2026-12-01

- **`USGC`** — **pre-existing: "Routes were replaced, not mig…** — promoted — ref: `USGC` — 2026-12-01

- **`Ln1w`** — **pre-existing: "...cannot be used to reach an…** — promoted — ref: `Ln1w` — 2026-12-01

- **`Eu3R`** — **pre-existing: "...a session that is no longe…** — promoted — ref: `Eu3R` — 2026-12-01

- **`AkeB`** — **pre-existing: "...of the earlier model no lo…** — promoted — ref: `AkeB` — 2026-12-01

- **`6Dgm`** — **pre-existing: "A tracked, planned follow-up…** — promoted — ref: `6Dgm` — 2026-12-01

- **`yXyt`** — **plan-added: "...an onUnauthenticated handler…** — dismissed — 2026-12-01 — reason: Not actionable: the phrase is a current-model statement, not history. The line
  docs/mod-users-spec.md:166 was changed by the plan (commit bc85fca0c3), but the plan's diff left
  "an `onUnauthenticated` handler that replaces the default redirect" word for word. "Replaces"
  describes runtime override behaviour: gui/src/lib/config.ts:61 documents the default
  unauthenticated redirect applied when no `onUnauthenticated` handler is configured, and
  gui/src/lib/api-host.test.ts:443 asserts the configured handler wins. No change needed.

- **`V8vm`** — **The sentence says EXECUTE is revoked from PU…** — fixed — ref: `phase-17-remediation-10/001-correct-auth-host-decision-records.md` — 2026-12-01

- **`f0YM`** — **D36 records the cookie attributes and reader…** — fixed — ref: `phase-17-remediation-10/001-correct-auth-host-decision-records.md` — 2026-12-01

- **`7Kdc`** — **D35 says the registered client origins are a…** — fixed — ref: `phase-17-remediation-10/001-correct-auth-host-decision-records.md` — 2026-12-01

- **`T1bt`** — **D35 says a registered client origin on a non…** — dismissed — 2026-12-01 — reason: Suggestion with low confidence and no change required: D35 wording (no CORS headers) is accurate for Access-Control headers and is the same wording docs/cors.md and client_cors.go comments use; Vary: Origin is deliberately still sent.

## Remediation

- Rounds used: 10 across all gates (resolved max_rounds: 4 per gate).
- Remediation tasks added: 23 (resolved max_tasks_per_remediation_round per round: 25).
- Remediation phases:
  - `remediation-01` — 3 task(s)
  - `remediation-02` — 1 task(s)
  - `remediation-03` — 1 task(s)
  - `remediation-04` — 6 task(s)
  - `remediation-05` — 2 task(s)
  - `remediation-06` — 2 task(s)
  - `remediation-07` — 4 task(s)
  - `remediation-08` — 2 task(s)
  - `remediation-09` — 1 task(s)
  - `remediation-10` — 1 task(s)
- Security review required: yes (at least one remediation phase carries `security_review: required`).

## Final Task State

# TODO

## Purpose and scope

Tracking document for the active plan.

## Tasks

### Phase 02 — Baseline Schema And Definer Liveness

- [x] [001-baseline-delegation-schema.md](./phase-02-schema-and-liveness/001-baseline-delegation-schema.md) — tier `sonnet-high` · branch `plan/managed-login-auth-host-02-001` · commit `83ec338f` · merge `782b03e1a0235dc40c71824c2f10e610c0d2c360`
- [x] [002-definer-liveness-and-gate.md](./phase-02-schema-and-liveness/002-definer-liveness-and-gate.md) — tier `opus-med` · branch `plan/managed-login-auth-host-02-002` · commit `ccd2a222` · merge `efdf4e124c38f3f051fb86cc9ac55aa3e5cf17dd`

### Phase 03 — Auth Host Server

- [x] [001-host-config-discovery-remote-mounting.md](./phase-03-auth-host-server/001-host-config-discovery-remote-mounting.md) — tier `sonnet-high` · branch `plan/managed-login-auth-host-03-001` · commit `84c6eaaf49d909b5a4a784cf511972784780d06c 1623d5ea081b080cbc78b692bdeb7caa74575ab3 db052a25e65eede6c9a4365ccf705a7fa136da8c` · merge `1724a510caa93dd392a7a92ee0f71195ea2d2fe1`
- [x] [002-delegation-authorize-and-redemption.md](./phase-03-auth-host-server/002-delegation-authorize-and-redemption.md) — tier `opus-high` · branch `plan/managed-login-auth-host-03-002` · commit `fca9ffb325d5a1a6935bc47cac1bb4c9df880c86 93600d7a9524e1d238b1db754bde0e014dfdca77 44575897d9ea5a5b4b48d5f2678f8dcf68d3713b` · merge `e229b407189b3fe447966fe6fe2c64a05ec14227`
- [x] [003-audience-gates-and-dynamic-cors.md](./phase-03-auth-host-server/003-audience-gates-and-dynamic-cors.md) — tier `opus-med` · branch `plan/managed-login-auth-host-03-003` · commit `f1f7e9c3` · merge `3b245c8dba9d1756b3a1b9f0aade05844e11435d`
- [x] [004-host-cookie.md](./phase-03-auth-host-server/004-host-cookie.md) — tier `opus-med` · branch `plan/managed-login-auth-host-03-004` · commit `bf24bb01` · merge `db994815f4a1d4da52510191d5ad1be5c5e10a36`

### Phase 04 — Users GUI Host Client

- [x] [001-gui-host-client-core.md](./phase-04-users-gui-host-client/001-gui-host-client-core.md) — tier `sonnet-high` · branch `plan/managed-login-auth-host-04-001` · commit `b2ab09e8` · merge `25f651e8ff2f99e664a5f5b06685feb39c8db5b6`
- [x] [002-authorize-and-callback-pages.md](./phase-04-users-gui-host-client/002-authorize-and-callback-pages.md) — tier `sonnet-high` · branch `plan/managed-login-auth-host-04-002` · commit `4bdb5ff0` · merge `5fc04817fa8583b2895c881ba90b6d9ef4afc611`

### Phase 05 — Security Tests, Mode Parity And Docs

- [x] [001-security-negative-matrix.md](./phase-05-security-parity-and-docs/001-security-negative-matrix.md) — tier `sonnet-high` · branch `plan/managed-login-auth-host-05-001` · commit `bd2584d4` · merge `c2cff2468b1603976b69153f84b58369dd1c0cd0`
- [x] [002-singleton-managed-parity.md](./phase-05-security-parity-and-docs/002-singleton-managed-parity.md) — tier `sonnet-high` · branch `plan/managed-login-auth-host-05-002` · commit `790ef4b1` · merge `a582d053fedf47410dfacb6a8387424de8ea312f`
- [x] [003-document-auth-host.md](./phase-05-security-parity-and-docs/003-document-auth-host.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-05-003` · commit `708c526e` · merge `4f77764d38ccdcb4854d2cc29ac59bfb4e390271`
- [x] [004-reword-session-and-cookie-contract.md](./phase-05-security-parity-and-docs/004-reword-session-and-cookie-contract.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-05-004` · commit `bc85fca0` · merge `2685452ba22d7dfbe56134df70c99c6aaa691d1d`

### Phase 06 — Documentation Updates

- [x] [001-update-architecture-docs.md](./phase-06-doc-updates/001-update-architecture-docs.md) — tier `sonnet-high` · branch `plan/managed-login-auth-host-06-001` · commit `c5194777` · merge `9522ae8d30b8c43830dd173ec4e76755c0acb819`

### Phase 07 — Release And Pin Readiness

- [x] [001-verify-pin-readiness.md](./phase-07-pin-readiness/001-verify-pin-readiness.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-07-001` · commit `bae71b42` · merge `a4b7c755`

### Phase 08 — Remediation Round 1

- [x] [001-narrow-definer-gate-oracle.md](./phase-08-remediation-01/001-narrow-definer-gate-oracle.md) — tier `opus-med` · branch `plan/managed-login-auth-host-08-001` · commit `0c6d1cf7` · merge `5526973280cb2ac038cca80ac4243ede393add3e`
- [x] [002-harden-delegated-child-schema.md](./phase-08-remediation-01/002-harden-delegated-child-schema.md) — tier `opus-med` · branch `plan/managed-login-auth-host-08-002` · commit `72268a2b` · merge `c8b310dc1a6a46779e2552a061979ffbf2be5948`
- [x] [003-allow-localhost-subdomain-origins.md](./phase-08-remediation-01/003-allow-localhost-subdomain-origins.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-08-003` · commit `f73506d6` · merge `ddbf2e16c5a91333bdffebe60e0b798d1871ff55`

### Phase 09 — Remediation Round 2

- [x] [001-bind-party-gate-to-holder-and-live-session.md](./phase-09-remediation-02/001-bind-party-gate-to-holder-and-live-session.md) — tier `opus-med` · branch `plan/managed-login-auth-host-09-001` · commit `c61c5189` · merge `5b15535504fa92fbc0e9c82b10d226237a6c6b4f`

### Phase 10 — Remediation Round 3

- [x] [001-test-gate-refuses-dead-credential.md](./phase-10-remediation-03/001-test-gate-refuses-dead-credential.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-10-001` · commit `1cd1faae` · merge `b49c6b78f5543d485a6c40a807382a0cd06787d7`

### Phase 11 — Remediation Round 4

- [x] [001-gate-sign-in-host-cookie-on-request-checks.md](./phase-11-remediation-04/001-gate-sign-in-host-cookie-on-request-checks.md) — tier `opus-med` · branch `plan/managed-login-auth-host-11-001` · commit `b18b2560` · merge `ac2af2013b827633f491903d4b6a62671610f7f5`
- [x] [002-refuse-delegated-impersonation-and-archived-origins.md](./phase-11-remediation-04/002-refuse-delegated-impersonation-and-archived-origins.md) — tier `sonnet-high` · branch `plan/managed-login-auth-host-11-002` · commit `1df7e400` · merge `364cf9cf2027fb38922866e5243623faa8a414d0`
- [x] [003-authorize-limiter-full-store.md](./phase-11-remediation-04/003-authorize-limiter-full-store.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-11-003` · commit `d598ca48` · merge `0e02c8ba476c1783398b1377743060df525d4de8`
- [x] [004-session-route-authentication-docs.md](./phase-11-remediation-04/004-session-route-authentication-docs.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-11-004` · commit `6fd79a61` · merge `576e8f7b008b522eff3e4c588688443a20b6de3a`
- [x] [005-stale-cookie-statements-in-api-reference.md](./phase-11-remediation-04/005-stale-cookie-statements-in-api-reference.md) — tier `sonnet-low` · branch `plan/managed-login-auth-host-11-005` · commit `eb9a660b` · merge `f3e29554233b75809dcb86180b1615b6fffd498f`
- [x] [006-delegation-actor-fallback.md](./phase-11-remediation-04/006-delegation-actor-fallback.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-11-006` · commit `db780a47` · merge `973d0a47c1e33929f80b8c5bab2d74d97cb2120c`

### Phase 12 — Remediation Round 5

- [x] [001-host-cookie-issuance-ignores-archived-apps.md](./phase-12-remediation-05/001-host-cookie-issuance-ignores-archived-apps.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-12-001` · commit `20e6cbe0` · merge `950c81c60bfc3e56663cfbe7dd6d8302c689db02`
- [x] [002-nullable-confirmation-profile.md](./phase-12-remediation-05/002-nullable-confirmation-profile.md) — tier `sonnet-low` · branch `plan/managed-login-auth-host-12-002` · commit `821dc97d` · merge `8aafb0a305500230c50549a38a5c205b073e58d2`

### Phase 13 — Remediation Round 6

- [x] [001-handoff-same-origin-credentials.md](./phase-13-remediation-06/001-handoff-same-origin-credentials.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-13-001` · commit `0c148140` · merge `c43338e32d399b010788df7c4455a3cf920b27d2`
- [x] [002-step-up-return-preserves-query.md](./phase-13-remediation-06/002-step-up-return-preserves-query.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-13-002` · commit `8e5d5c08` · merge `00b7f8479db227ba4a40fe65732752325304058d`

### Phase 14 — Remediation Round 1

- [x] [001-least-privilege-client-app-grants.md](./phase-14-remediation-07/001-least-privilege-client-app-grants.md) — tier `opus-med` · branch `plan/managed-login-auth-host-14-001` · commit `fe370f86` · merge `3df5baf804d62c174852a1b65488fc4e11def31a`
- [x] [002-harden-open-redirect-matrix.md](./phase-14-remediation-07/002-harden-open-redirect-matrix.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-14-002` · commit `1fd2405e` · merge `8d164482d0a9d01f54756010d5d12f3d8af54837`
- [x] [003-readme-cors-authorize-exclusion.md](./phase-14-remediation-07/003-readme-cors-authorize-exclusion.md) — tier `sonnet-low` · branch `plan/managed-login-auth-host-14-003` · commit `256ca5da` · merge `3712b1ab33e584933263001b05208dc91fd96d16`
- [x] [004-harden-mode-parity-tests.md](./phase-14-remediation-07/004-harden-mode-parity-tests.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-14-004` · commit `5c3367e9` · merge `29889059beb64e7dae7934c9f9253cd63672db43`

### Phase 15 — Remediation Round 8

- [x] [001-document-host-only-party-policy-writes.md](./phase-15-remediation-08/001-document-host-only-party-policy-writes.md) — tier `sonnet-low` · branch `plan/managed-login-auth-host-15-001` · commit `bb20db2e` · merge `37cafd33fb2d41f8e8d7fa75588e630c629bc438`
- [x] [002-reattach-routeset-doc-comment.md](./phase-15-remediation-08/002-reattach-routeset-doc-comment.md) — tier `sonnet-low` · branch `plan/managed-login-auth-host-15-002` · commit `f5ebd669` · merge `bec26d12f94b41111be119426199b809da0c4ff5`

### Phase 16 — Remediation Round 9

- [x] [001-scope-oidc-providers-read-in-host-only-docs.md](./phase-16-remediation-09/001-scope-oidc-providers-read-in-host-only-docs.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-16-001` · commit `512ddbd7ab6296140d0a8a0f69bb386864379f1e` · merge `fec718627cf1c3f2f32051f75a4676c46ba8f305`

### Phase 17 — Remediation Round 10

- [x] [001-correct-auth-host-decision-records.md](./phase-17-remediation-10/001-correct-auth-host-decision-records.md) — tier `sonnet-med` · branch `plan/managed-login-auth-host-17-001` · commit `dc186865bc0bccd614ae75989a90e612494d8d91` · merge `8a8cd46be8a31ecab7d1b5d746bab4d4bdc0739e`
