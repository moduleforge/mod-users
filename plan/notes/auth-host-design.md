# Auth Host Design

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

The decided substance of the managed-app login and session architecture, copied into this repo so every task agent of this plan has it without leaving the repository. It is the design mod-users implements. The cross-repo contract doc authored upstream (`docs/mf-standards/architecture/auth-host-design.md`, present once the manager bumps the `docs/mf-standards` submodule) is authoritative wherever it is more specific than this note: the host cookie's name, value, `SameSite`, path and when it is set; the authorize rate-limit requirement; and the authorize error cases. If that contract doc and this note disagree, follow the contract doc and report the disagreement.

The note closes with [code-verified findings](#code-verified-findings-from-planning) made while planning, which the original design did not cover.

## Summary

mod-users becomes a small first-party **authorization host**, and every app becomes a **resource server** that only verifies tokens. The host is the app's own server in singleton mode and MFManager in managed mode. A browser signs in once at its host. Any app it opens then gets its own session: a **delegated child session** of the host session, bound to that app, delivered by a PKCE-bound one-time code. The code is the existing `login_handoff` challenge, redeemed at the existing `POST /v1/auth/handoff`. Access tokens stay per app (`aud` = app slug). Revocation stays per request: apps check session liveness through a `SECURITY DEFINER` `session_liveness` that also checks the parent session, so logging out at MFManager ends every app session on its next request. Refresh, logout, profile switch, fork and step-up always go to the host, the only party that writes session state. The only difference between singleton and managed mode is one setting, `AUTH_HOST_URL`: unset means "I am my own host", set means "my host is over there". No app contains login code and no app code branches on install mode.

## User decisions

| # | Decision |
|---|---|
| D1 | A **host cookie is accepted** so SSO works with no MFManager tab open: `HttpOnly`, `Secure`, `SameSite`, host-only (no `Domain`), path-scoped to the authorize and logout endpoints, CSRF and login-CSRF protection through PKCE plus `state`, cleared on logout. The cookie makes SSO durable across all managed apps and is read only by the authorize and logout endpoints; business routes authenticate with bearer tokens. It is a **security-review item**. The cookie value is an opaque reference resolving only to the live host session, never an access or refresh token; it never authenticates a business API call and never yields a host access token |
| D2 | In-app logout ends that app's child session only. "Sign out everywhere" is host logout |
| D3 | Reverse the "no authorization endpoint" and "not an SSO provider" non-goals **for registered first-party apps only**. No OIDC ID tokens, discovery document or third-party clients; not a general identity provider or OIDC issuer |
| D4 | Gate client-credentials tokens: mint-time `login` gate, use-time gate, peer grants |
| D5 | A child session lives exactly as long as its parent (no separate cap) |
| D6 | No delegation from an impersonation session (as `Fork` already refuses) |
| D7 | Singleton keeps direct login (`app` = own slug); no authorize-to-self round trip |
| D8 | Apps and MFManager share one Postgres and one `mod_users`; a host introspection endpoint for a separate-database target is deferred |

## Fixed premises

- **Managed app roles cannot write `mod_users`, and cannot read `sessions`, `session_factors`, `session_refresh_tokens` or `auth_challenges`.** MFManager's provisioner revokes these on every pass; a session write is a direct path to minting a session for any principal. Nothing here grants apps a write.
- **Apps and MFManager share one Postgres and one `mod_users`** (D8). Liveness for apps depends on it.

## Roles

- **Authorization host.** A mod-users instance with write access to `mod_users`. It runs sign-in, session creation, refresh, logout, switch, fork, step-up and delegation. Every instance is its own host unless `AUTH_HOST_URL` is set. MFManager is always a host; a singleton app is its own host.
- **Client app (resource server).** A mod-users instance with `AUTH_HOST_URL` set: a managed app. It mounts only the verifier and authenticator, plus the public discovery endpoint and read routes that need no session-table access. It mounts no session-writing route and uses no signing key. Its SPA performs every session operation against the host.
- **Delegated child session.** A `mod_users.sessions` row for `(principal, app_id = client app)` whose `parent_session_id` names the host-audience session it came from. Its factors, `acr`, `amr` and `auth_time` are copied from the parent. It is live only while the parent is live.

## Host selection

- `AUTH_HOST_URL` unset: local host mode. `GET /v1/auth/host` (public) answers `{mode: "local"}`.
- `AUTH_HOST_URL` set: remote host mode. `GET /v1/auth/host` answers `{mode: "remote", api_base_url, authorize_url, client_id}`, where `client_id` is the app's own slug. In this mode the app's mod-users does not mount login, register, password reset, email-code, OIDC, handoff, token, session, impersonation or `/v1/me` credential-write routes, and its OIDC onboarding gate (`requireOIDCConfirmed`) is a no-op. This replaces each app's hand-written managed auth gate.
- users-gui `signIn()` branches on `/v1/auth/host`: local shows `LoginForm` (today's flow, `app` = own slug); remote runs the authorize flow below. users-gui carries a second base URL, `authHostUrl`, for every session call. The branch lives inside users-gui and mod-users route registration only, selected by the one setting.

## Managed mode sequence

1. The user signs in at MFManager (`LoginForm`, `POST /v1/auth/login`). The host creates session P (host audience) with per-tab refresh lineages and, per D1, sets the host cookie.
2. "Open App A" is a plain top-level navigation to App A (`/open/<deploymentId>` stays on MFManager's side and only navigates).
3. App A GUI calls `GET /v1/auth/host` on its own API and receives `remote`, `authorize_url`, `client_id = A`.
4. App A GUI generates a PKCE verifier and `state`, stores both in tab `sessionStorage`, and navigates to `<host GUI>/auth/authorize?client_id=A&code_challenge=<S256>&state=<state>`.
5. The host's `AuthorizePage` obtains the host session: its own tab token, else a sibling host tab over the existing BroadcastChannel fork (`gui/src/lib/fork.ts`), else the host cookie (D1), else it shows `LoginForm`. It calls `POST /v1/session/authorize {client_id, code_challenge, code_challenge_method: "S256", state}`.
6. The host finds or creates the live child C(P, A) (one live child per pair), copies factors and `auth_time`, runs the app's `login` gate, and creates a `login_handoff` challenge bound to `code_challenge`, 60 seconds, single use. It answers `{redirect_url: <registered origin of A>/auth/callback#code=..&state=..}`. The redirect target is built server-side from the registered client origins only.
7. The host GUI navigates to `redirect_url`. App A's `AuthCallbackPage` checks `state`, redeems with `POST {host}/v1/auth/handoff {code, verifier}` (CORS), and scrubs the fragment with `history.replaceState`.
8. The host answers with an access token (`aud = A`, `sid = C`) and a refresh token on C's lineage.
9. App A GUI calls App A API with `Authorization: Bearer`. App A API runs `session_liveness` (DEFINER): C live, P live, gate ok.

- **Opening app B after A.** Same steps with `client_id = B`; no prompt, two redirects. B gets child C_B with `aud = B`. A's token is rejected at B.
- **Refresh.** users-gui calls `{host}/v1/auth/token grant_type=refresh_token` with C's rotating refresh token. Rotation and reuse detection are unchanged. Refresh fails once P is dead.
- **Logout (D2).** In-app logout calls `{host}/v1/session/logout` with C's token and revokes C only. Host logout revokes P, which cascades to every child (`parent_revoked`), and clears the host cookie.
- **Revocation.** Removing the user's `login` grant on app A fails the next request at A through the per-request invite-only gate. Disabling the principal or revoking a credential revokes P and the children (they share P's factor credentials).
- **Expiry (D5).** C's `expires_at` equals P's. Access TTL stays at most 1 h; refresh-lineage idle stays `AUTH_SESSION_IDLE_TIMEOUT`.
- **New tab of app A.** users-gui forks from a sibling app-A tab (`POST {host}/v1/session/fork` with C's token), or re-authorizes.
- **Expired session at an app.** users-gui's unauthenticated handling re-runs the remote sign-in (authorize at the host); the user is prompted only if P is gone.

## Singleton mode (D7)

`AUTH_HOST_URL` unset, so `/v1/auth/host` answers `local`. users-gui shows `LoginForm`, which posts `/v1/auth/login` with `app` = own slug; the resulting session is the app's session. Refresh, logout and switch hit the same server. The verifier, `Authenticator` and DEFINER liveness are identical code; DEFINER is a no-op difference because the app owns `mod_users`. A singleton host still mounts `POST /v1/session/authorize`, but with no registered client origins every request is refused. MFManager's own GUI follows exactly this path, because MFManager is its own host.

## A new mfgen-generated app

Server side, nothing: the mod-users manifest already wires the auth stack, and remote-host behavior comes from env MFManager injects (`AUTH_HOST_URL`, plus the existing `JWT_VERIFY_PUBLIC_KEYS`, `AUTH_ACCEPTED_AUDIENCES` and `AUTH_DEFAULT_AUDIENCE`). GUI side, `<AuthProvider>` plus one route, `USERS_GUI_ROUTES.authCallback` (`/auth/callback`) mounting `AuthCallbackPage`. An app reads its token only through users-gui.

## Host routes and CORS

| Route | Caller | Rule |
|---|---|---|
| `GET /v1/auth/host` | client app's own SPA, on the client app API | public discovery |
| `POST /v1/session/authorize` | host GUI | requires a **host-audience, non-delegated, non-impersonation** session (bearer, or host cookie per D1) |
| `POST /v1/auth/handoff` | client SPA (CORS) | redeems the child's code with the verifier; existing route plus the parent-live check |
| `POST /v1/auth/token` (refresh) | client SPA (CORS) | refresh on the child's lineage |
| `POST /v1/session/*` (logout, switch, fork, step-up) and `GET /v1/session` | client SPA (CORS) | accepts a registered client audience, acting on that token's own session only |
| every other host route | host clients | accepts only the host's own audience |

- **Same-origin deployment (decided).** The host's GUI and API are served from one origin by a front door routing by URL path (API paths `/v1/*`, `/healthz`, `/readyz` and the discovery endpoints to the API service; everything else to the GUI service; GUI at `/`; separate services retained). A `/gui` prefix is rejected: users-gui routes are absolute and navigate with hard navigations, and backend-built links assume the GUI at `/`. So the host cookie is first-party and same-origin for authorize and logout (`SameSite` Lax or Strict works, no credentialed CORS for those endpoints), and the users-gui client sends those two calls with `credentials: 'same-origin'`. The CORS allow-list below is for client-app origins calling host-only operations with bearer tokens.
- **Cookie scoping across ports.** Cookies ignore ports, so a host on `localhost:3200` and apps on other `localhost` ports would share a cookie jar. The cookie name and `Path` must be scoped so hosts on one hostname with different ports cannot share it (or local runs use distinct hostnames), per the contract doc.
- **Followup x3It decision.** The static `AllowCredentials` policy for explicit allow-lists is kept as is; the host cookie does not depend on it and the dynamic client-origin policy never allows credentials. Recorded for the manager to resolve the followup.
- CORS at the host is dynamic: the allow-list is exactly the registered client origins (`mod_users.app_client_origins`), only on the token, handoff and session routes, added to the static `CORS_ORIGINS` policy. Client calls use `credentials: 'omit'`.
- MFManager must pin its own `AUTH_ACCEPTED_AUDIENCES`. Today it is empty, and the default policy accepts any registered app slug, which becomes dangerous once user tokens with app audiences exist.

## Data model (static baseline only)

- `sessions.parent_session_id BIGINT REFERENCES mod_users.sessions(id)`, indexed. Invariants (`MF101`): the child's principal equals the parent's; the parent has no `parent_session_id` and no `impersonator_session_id`; the child's `app_id` is non-null and differs from the parent's; `expires_at <= parent.expires_at`; a child is not itself an impersonation; `parent_session_id` is immutable.
- Partial unique index on `(parent_session_id, app_id) WHERE revoked_at IS NULL`: one live child per pair.
- `session_factors`: the child's rows copy the parent's credential ids and `asserted_acr`; the child's `auth_time` is the parent's, not now.
- `session_refresh_tokens`: unchanged; lineages hang off the child.
- `auth_challenges`: the `login_handoff` kind carries `session_id` = child (which binds the code to the app through the child's `app_id`) and `binding_hash` = `code_challenge`; 60 s expiry and single-use consumption are existing behavior.
- `mod_users.app_client_origins (app_id → public.apps, origin TEXT)`: new; the registered browser origins of each client app; drives the redirect target and CORS. Written by the host (MFManager at deploy, in-process through a mod-users service). Empty in singleton.
- Whatever server-side state the host cookie's opaque reference needs (per the contract doc).
- Tokens: unchanged shape. `aud` = `apps.slug` of the child's `app_id`; `sid` = child uuid. No multi-audience tokens.

## Liveness for apps that cannot read sessions

The host writes every row, in-process, as the role that owns `mod_users`. `session_liveness` becomes `SECURITY DEFINER`, owned by the migrating role, `search_path` pinned (already `pg_catalog, pg_temp`) and every reference schema-qualified, and adds `parent_session_ended` for a delegated child whose parent is revoked or expired, beside the existing impersonation clause. Nested INVOKER functions run as the definer inside it. The surrounding Go `sessionLivenessSQL` joins only relations apps can already read. "An app verifies sessions only through `session_liveness`."

## Access: who may use an app

One mechanism: mod-users' invite-only app gate. Managed apps are seeded `invite_only = true` (MFManager's job). Access is a mod-authz `login` grant on the app's entity, checked at delegation, at redemption and on every request. Owner provisioning grants `login` on the app entity to the deployment's ownership subject; non-owners are further grants.

## Client-credentials audience gate (D4)

Any API-key holder can today mint a `client_credentials` token for app B's audience that B accepts. Closed by three things together:

1. Mint-time gate: `client_credentials` with `app` runs the same app `login` gate for the API key's profile.
2. Use-time gate: the per-request invite-only gate also applies to `cid` tokens (the credential liveness path reports the `invite_only` of the token's audience app).
3. `invite_only = true` on managed apps, with MFManager granting `login` on app B to the service principals of declared peers (MFManager's job).

Durable docs call this the client-credentials audience gate and never cite a finding id.

## Security considerations

| Threat | Mitigation |
|---|---|
| Credential in URL | Only a 60 s, single-use, PKCE-bound code in the URL fragment, scrubbed with `history.replaceState`; the verifier never leaves the client tab and is compared in constant time inside the consuming transaction |
| Code replay or interception | Single-use consumption in one transaction; PKCE binding generated by the redeemer; redirect target built server-side from registered origins only (no open redirect) |
| Login CSRF / session fixation at the app | PKCE plus `state` checked by `AuthCallbackPage` |
| App A replays a user's token at app B | B accepts only `aud = B` |
| App A replays a user's token at the host's business API | Client audiences accepted only on the session routes, acting on the token's own session; MFManager pins `AUTH_ACCEPTED_AUDIENCES` |
| SSO pivot: app A authorizes itself into app B | Authorize requires a host-audience, non-delegated parent; enforced in the handler and by the schema invariant |
| Delegation from impersonation (D6) | Refused |
| Compromised app server | Cannot write sessions, cannot mint, sees only its own audience; DEFINER liveness is a boolean oracle needing a 128-bit session uuid (accepted) |
| XSS in app A | Bounded to `aud = A` and the life of P; `refresh_reuse` revokes C; authorize needs a host-origin session |
| Authorize abuse / row spam | One live child per (parent, app); rate limit on authorize; the `login` gate |
| Host cookie (D1) | The D1 rules; security-review item |
| Revocation and logout propagation | Liveness on every request reads child and parent |

Failure modes: host down means apps keep serving until access tokens expire (liveness is a DB call), while refresh and new sign-ins fail. A missing origin registration gives a clean authorize refusal; a missing grant gives `users.app_login_not_granted`.

## What this replaces

Deleted by the wider program (not in this repo, but mod-users docs must not describe them as current): the bespoke `GET /v1/mfmanager/callback` and its replay cache, the `mfidp` audience-token (`aud+jwt`) mint with its discovery and JWKS, the `MFIDP_*` and `NO_OIDC_ACCOUNTS` env, the owner `cred_oidc` link and `managed_app_owner_identities`, and each app's hand-written managed auth gate and identity guard. `MFMANAGER_LOGIN_URL` is no longer the expiry bounce target.

## Code-verified findings from planning

These were verified against this repo while planning and change the scope relative to the original design:

- **The owning-party gate also reads session tables.** `mod_users.session_meets_party_policy`, `session_policy_factors`, `profile_availability` and `session_acr*` read `mod_users.sessions` and `session_factors` (`model/migrations/sql/0100_baseline.sql`). The Go `Authorizer` prelude calls `mod_users.owning_party_gate(...)` (`api/internal/authz/authz.go`), and every generated list-access function calls `mod_users.access_row_permitted(...)`, on every gated request at an app. Making only `session_liveness` DEFINER would leave every party-owned authorization and list query at a managed app failing with SQLSTATE 42501 for a session token. The SQL entry points an app role reaches with a session token must all be DEFINER (or one shared DEFINER core they call), with an integration test as a restricted role that proves it.
- **Consumers use mod-users' own server and fixed route mounts.** A generated `main.go` (for example `app-mftodo/cmd/server/main.go`) calls `server.New(cfg)` from `github.com/moduleforge/mod-users/api/server` and mounts every mod-users prefix unconditionally through the registrars (`authhandlers.RegisterRoutes`, `handlers.RegisterSessionRoutes`, ...). So dynamic CORS belongs in `api/internal/server` (or a mod-users middleware), and remote-host route suppression must live inside the registrars or handlers, selected by config, so no generated code and no mfgen change is needed. Any new manifest entry still needs its facade re-export in `api/handlers/handlers.go`.
- **`/v1/session/*` sits behind the manifest-mounted `requireAuth`.** Authorize-by-cookie and client-audience acceptance on the session routes therefore need either an authenticator option on that prefix's middleware or a distinct middleware entry; whichever is chosen, the cookie must be accepted on exactly the endpoints the contract doc names.
- **Existing handoff machinery already binds most of what the code needs.** `auth_challenges` has `binding_hash`, `session_id`, `expires_at` and `consumed_at`; `ExchangeHandoff` (`api/internal/service/session_flows.go`) already consumes in one transaction and compares the verifier in constant time. What is missing is the parent-live check and, if the contract doc asks redemption to present the client, an explicit client binding.
- **`afterRevoke` already cascades to impersonation children** (`api/internal/service/session_service.go`); delegated children follow the same pattern with `parent_revoked`, which the `revoke_reason` CHECK already allows.
