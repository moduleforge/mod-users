# Delegation Authorize And Redemption

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Implement delegated child sessions, `POST /v1/session/authorize`, redemption through the existing `POST /v1/auth/handoff`, the client-origin registry API the host's deployer (MFManager) calls in-process, the revocation cascade, parent-live checks, and child-only in-app logout. Implementation task; the core security change of the plan; security review applies. Read the [auth host design note](../notes/auth-host-design.md) and the session-model, routes, refresh/logout and security sections of `docs/mf-standards/architecture/auth-host-design.md`.

Out of scope: client-audience acceptance on the session routes, host-route audience refusal, CORS and client-credentials gates (next task); the cookie (task after that). This task's authorize requires a bearer token.

## Requirements

1. **Client-origin registry**: a service on the exported facade (`api/usersservice`, for example `AppClientOriginService` with `RegisterOriginInTx`, `RemoveOriginInTx`, `ListOriginsInTx` by app) so MFManager can register a client app's origins at deploy in its own transaction. Validate origins with the same parser as `CORS_ORIGINS` plus the schema CHECK. Provide it in `moduleforge.module.yaml` `provides.services` and re-export through the facade. No HTTP route (the host's deployer writes in-process); say so in the doc comment.
2. **`SessionService.DelegateInTx(ctx, tx, parentSessionID, clientAppSlug, codeChallenge)`** (exported on the facade alias):
   - Load the parent with a row lock. Refuse when the parent is revoked or expired, is itself delegated, is an impersonation (D6), or its audience is not the host's own (the parent's `app_id` is NULL or the host's own app, and not a registered client app).
   - Resolve the client app by slug; refuse an unknown or archived app, and an app with no registered origin.
   - Find the live child for `(parent, app)` (reuse it; refresh nothing on it) or create one: same principal, `app_id` = client app, `parent_session_id` = parent, `acr`/`amr`/`auth_time` copied, `expires_at` = parent's (D5), factors copied (credential ids and `asserted_acr`, `verified_at` copied). Handle the unique-index race by re-reading the winner.
   - Run the app `login` gate for the acting profile (the profile carried by the parent's access token if available to the app, else the landing chain), exactly as sign-in does (`gateFor`); a refusal leaves no child row behind (roll back a newly created child).
   - Create a `login_handoff` challenge with `session_id` = child, `binding_hash` = `code_challenge`, 60 s, through the existing challenge code; return the raw code once.
   - Observe a `login` audit event for a newly created child (and nothing for reuse), with the parent session id in the metadata; follow the existing observation vocabulary and confirm it against mod-audit's contract if the integration harness links mod-audit.
3. **`POST /v1/session/authorize`** in `api/internal/handlers/session`: body `{client_id, code_challenge, code_challenge_method, state}` decoded strictly; `code_challenge_method` must be `S256`; `code_challenge` must be 43 base64url characters; `state` required, bounded length, opaque (never interpreted). The caller's token must be host-audience, non-delegated and non-impersonation. Answer `{redirect_url}` = `<registered origin>/auth/callback#code=<code>&state=<state>` (URL-encode both). The origin is the app's registered origin; with more than one registered origin, follow the contract doc (for example an explicit `redirect_origin` that must match a registered one), never a caller-supplied URL that is not registered. Error cases and codes exactly as the contract doc lists them for an unregistered `client_id`, an unregistered origin, a missing grant (`403 users.app_login_not_granted`, or the step-up action), and a delegated or impersonation source; keep the module's error precedence (401, 400, 403, 404, 409). `Cache-Control: no-store`. Add it to `api/openapi.yaml`.
4. **Rate limit** on authorize as the contract doc requires (per parent session and per client); if the contract doc states only a requirement, implement a small in-process limiter with a documented default and a config knob only if the doc asks for one. Exceeding it answers `429` in the repo's error vocabulary.
5. **Redemption** (`ExchangeHandoff`, `api/internal/service/session_flows.go`): keep the existing single-use, constant-time verifier semantics (a wrong verifier does not spend the code). Add: a child whose parent is dead is refused like a dead session; the issued access token's `aud` is the child's app slug and `sid` the child; a refresh lineage is minted on the child only if the contract doc says the client gets one (the note says yes); the login gate re-runs (it already does). If the contract doc requires the redeemer to present `client_id`, bind and check it.
6. **Parent-live checks**: `Refresh`, `Fork`, `Switch`, step-up, `Current` and `SessionService.live()` treat a delegated child whose parent is revoked or expired as dead (`401 users.session_revoked` or the existing equivalent), consistent with `session_liveness`.
7. **Cascade**: `afterRevoke` (`api/internal/service/session_service.go`) revokes the live delegated children of each revoked session with `parent_revoked`, alongside the impersonation children; every revoke path (logout, admin revoke, credential revocation, principal disable, refresh reuse, profile end) reaches it. Revoking a child never touches the parent.
8. **Logout (D2)**: `POST /v1/session/logout` with a child's token revokes that child only. With a host session's token it revokes the host session and, through the cascade, its children. The impersonation logout behavior is unchanged.
9. **No delegation through other doors**: `Fork` and `Switch` keep the session's app; no route creates a child except authorize.
10. **Tests**: service unit tests where the existing fakes allow, and integration tests (new file, for example `delegation_integration_test.go`) for: create and reuse the child; factors and `auth_time` copied, `expires_at` equal to the parent's; the login gate at delegation and at redemption (invite-only app with and without the grant); redemption giving `aud` = app slug and `sid` = child; replayed, expired and PKCE-mismatched codes refused (mismatch does not spend); authorize from a child token, an impersonation token and a revoked parent refused; unknown or unregistered client refused; host logout cascades to children and their next refresh fails; child logout leaves the parent and siblings live; credential revocation and principal disable end the children; rate limit triggers.

## Validation

- `make build.api`, `make test`, `make lint` pass; the integration suites pass on an ephemeral `postgres:16` container per `AGENTS.md`.
- `grep -n "/v1/session/authorize" api/openapi.yaml` matches.
- Every new manifest entry has its facade re-export (`grep` the new symbol names in `api/handlers/handlers.go` or `api/usersservice`).
- The report states the chosen landing-profile rule, multiple-origin rule, rate-limit rule and error codes, each traced to the contract doc.

## Metadata

architectural_impact: true

## Assumptions

- Phase 2 is merged. Parallel-eligible with the host config task (rebase on shared files if it merged first).
- The child's acting profile defaults to the parent token's acting profile when that profile is available for the app; if the contract doc says otherwise, follow it.

## References

- [Auth host design note](../notes/auth-host-design.md) — sequence, session model, security table, code-verified findings.
- `api/internal/service/session_service.go` — `CreateSessionInTx`, `createSessionRow`, `live`, `gateFor`, `afterRevoke`, `issueAccessToken`, `mintRefreshInTx`.
- `api/internal/service/session_flows.go` — `ExchangeHandoff`, `Refresh`, `Fork`, `Switch`, `Logout`, `ResolveApp`.
- `api/internal/service/challenge_service.go`, `api/internal/auth/handoff_challenge.go` — `login_handoff` creation and S256 comparison.
- `api/internal/handlers/session/handler.go`, `api/usersservice/`, `moduleforge.module.yaml`.

## Checkpoint hints

- After the client-origin registry.
- After `DelegateInTx` and its tests.
- After the authorize handler and rate limit.
- After redemption, parent-live checks, cascade and logout.
- After the integration tests.
