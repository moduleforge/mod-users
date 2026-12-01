# Audience Gates And Dynamic Cors

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Make the host accept a registered client app's audience only on its session routes (acting on that token's own session), refuse it everywhere else even when `AUTH_ACCEPTED_AUDIENCES` is empty, close the client-credentials audience gap with a mint-time and a use-time gate, and allow CORS from registered client origins on the token, handoff and session routes only. The dynamic allow-list exists for client-app origins calling host-only operations with bearer tokens; it is not for the host's own GUI, which is same-origin with the host API (see the deployment premise below). Implementation task; security review applies. Read the routes/CORS, client-credentials and security sections of `docs/mf-standards/architecture/auth-host-design.md` and the [auth host design note](../notes/auth-host-design.md).

## Deployment premise

The host's GUI and API are served from one origin by a front door that routes by URL path: API paths (`/v1/*`, `/healthz`, `/readyz` and the discovery endpoints) go to the API service and everything else goes to the GUI service, with the GUI at `/` and the two services kept separate. A `/gui` prefix is out of scope (users-gui routes are absolute and navigate with hard navigations). Consequently the host cookie's two endpoints (authorize and logout) are same-origin, first-party requests, so credentialed CORS is not needed for them, and this task must not add any. Only client-app origins are cross-origin to the host, and they send bearer tokens with `credentials: 'omit'`.

## Requirements

1. **Session-route authentication at the host**: the `/v1/session` prefix accepts a bearer whose `aud` is a registered client app (an app with at least one row in `app_client_origins`) in addition to the host's own audiences, through an authenticator option or a distinct manifest middleware (for example `requireSessionAuth`), with its facade re-export. Such a token acts only on its own session (the handlers already act on `Identity.SessionID`; confirm no session route takes another session id). `POST /v1/session/authorize` refuses a client-audience token even here (host-audience only).
2. **Every other host route refuses client audiences**: in the authenticator's audience policy (`api/internal/auth/carrier.go` `newAudiencePolicy`/`check`, and the liveness SQL's registered-app lookup), a token whose `aud` is a registered client app is refused on every prefix except the session routes, independent of `AUTH_ACCEPTED_AUDIENCES`. This is what makes an unpinned MFManager safe as a fallback; MFManager must still pin its list (the docs task documents that). In remote mode (a client app) the policy is the app's own pinned audience only (validated at startup by the host config task).
3. **Client-credentials mint-time gate** (`ClientCredentials`, `api/internal/service/session_flows.go`): with an `app` named, run the same app `login` gate for the API key's acting profile before issuing (refusal `403 users.app_login_not_granted` or the step-up action, in the token endpoint's error shape). A request naming no app keeps its current audience.
4. **Client-credentials use-time gate**: `credentialLivenessSQL` (`api/internal/auth/authenticator.go`) also returns the `invite_only` flag of the token's audience app (looked up by the `aud` slug through `public.apps`; no session-table join), and the authenticator runs the same per-request `login` gate for `cid` tokens it runs for session tokens.
5. **Dynamic CORS** in `api/internal/server/server.go` (consumers call `server.New(cfg)`): requests to `/v1/auth/token`, `/v1/auth/handoff` and `/v1/session/*` (and their preflights) from an origin present in `mod_users.app_client_origins` get CORS headers allowing that exact origin, the methods and headers those routes use, no credentials (`Access-Control-Allow-Credentials` absent), and `Vary: Origin`. Every other route keeps the static `CORS_ORIGINS` policy unchanged, and a registered client origin gets no CORS headers there. The lookup is a cheap indexed query per cross-origin request (a short-lived cache is acceptable only if it is invalidated or bounded to seconds; state the choice). In remote mode the dynamic policy is off. No credentialed CORS is added for any origin, and none is needed for authorize or logout. Keep the `DEPLOY_MODE` and wildcard rules of `docs/cors.md` intact. Since `server.New` has no pool today, wire the lookup through the narrowest seam (for example an option or a middleware the manifest mounts) and report how a consumer gets it without editing generated code; if that is impossible without an mfgen change, halt and report.
6. **Tests**: unit tests for the audience policy matrix (host audience, client audience on session routes, client audience on another route, unknown audience, empty versus pinned accepted list, remote mode); integration tests for a client token on `GET /v1/session`, `/switch`, `/fork`, `/logout` (own session only) and refused on `/v1/me` and `/v1/principals`; client-credentials mint refused without the grant and allowed with it, and a `cid` token refused on the next request after the grant is removed; CORS tests (`api/internal/server/cors_test.go` style) for an allowed origin on each of the three route groups, a rejected unregistered origin, a registered origin on a non-session route, preflight shape, and no credentials header.

7. **Decide followup x3It (static `AllowCredentials` on a Bearer API) here.** Decision: keep the static policy's `AllowCredentials` for explicit allow-lists exactly as is (it is off for the wildcard `local` default), and do not extend it to the dynamic client-origin policy. Rationale: with the host GUI same-origin, the host cookie needs no CORS at all, so this plan neither depends on nor widens `AllowCredentials`; the remaining consumers are the two OIDC start POSTs, which send `credentials: 'include'` for the `oidc_state` cookie and are cross-origin only when a deployment serves GUI and API from different origins; narrowing it to those two routes would need route-scoped handling outside this task's scope. Implement no behavior change for it, add a test that pins the dynamic policy to no credentials and the static policy to its current behavior, state the rationale in a comment at the `AllowCredentials` line and in `docs/cors.md`'s wording (via the docs task), and report the decision so the manager can resolve the followup.
8. **Same-origin tests**: a test or documented assertion that a request from the host's own origin to authorize and logout needs no CORS headers (same-origin requests carry none), and that a registered client origin never receives `Access-Control-Allow-Credentials`.

## Validation

- `make build.api`, `make test`, `make lint` pass; integration suites pass on an ephemeral `postgres:16` container per `AGENTS.md`.
- `grep -n "Allow-Credentials\|AllowCredentials" api/internal/server/server.go` shows credentials are never allowed on the dynamic client-origin policy.
- The report includes the audience and CORS decision tables as implemented.

## Metadata

architectural_impact: true

## Assumptions

- The delegation task is merged (client-origin registry and authorize exist).
- Followup x3It is decided in this task (requirement 7); the report states the decision and that the host cookie does not depend on credentialed CORS.

## References

- [Auth host design note](../notes/auth-host-design.md) — routes and CORS, client-credentials gate, code-verified findings.
- `api/internal/auth/carrier.go`, `api/internal/auth/authenticator.go`, `api/internal/auth/middleware.go`.
- `api/internal/service/session_flows.go` — `ClientCredentials`.
- `api/internal/server/server.go`, `api/internal/server/cors_test.go`, `docs/cors.md`.
- `moduleforge.module.yaml`, `api/handlers/handlers.go`.

## Checkpoint hints

- After the audience policy and session-route authentication.
- After the client-credentials gates.
- After dynamic CORS.

## Status

- **Outcome:** succeeded, 2026-12-01.
- **Validation:** `make build.api`, `make test` and `make lint` pass. The integration suites (`internal/authz`, `internal/config`, `internal/integration`) pass against an ephemeral `postgres:16` container. `grep` of `server.go` shows only the static `AllowCredentials: !wildcard` line, and its comment states that the dynamic policy always sets `AllowCredentials: false`. The provenance check is clean.
- **Affected files:** `api/internal/auth/{carrier,authenticator,identity,middleware}.go`, `api/auth/auth.go`, `api/internal/service/session_flows.go`, `api/internal/handlers/session/{authorize,handler}.go`, `api/internal/server/{server,client_cors}.go`, `api/server/server.go`, `api/internal/config/{config,client_origins}.go`, `api/config/config.go`, `api/cmd/server/main.go`, `moduleforge.module.yaml`, `api/openapi.yaml`, plus doc drift fixes in `AGENTS.md`, `README.md`, `.env.example`, `docs/architecture.md`, `docs/architecture/sessions-and-tokens.md`, `docs/jwt-eddsa.md`, `docs/mod-users-spec.md` and `docs/consumer-upgrade-notes.md`. Tests: `api/internal/auth/{carrier,authenticator,app_gate}_test.go`, `api/internal/server/client_cors_test.go`, `api/internal/config/client_origins_test.go`, `api/internal/handlers/session/authorize_test.go`, `api/internal/integration/{audience_gates,delegation,definer_liveness,harness}_integration_test.go`, `api/internal/service/sessionless_contexts_test.go`.
- **Session-route seam:** a new manifest middleware, `requireSessionAuth` (`auth.NewRequireSessionAuth`, re-exported in the `api/auth` facade), is mounted on `/v1/session`. The authorize handler refuses an Identity marked `ClientAudience` with 403 `users.delegation_not_allowed`.
- **CORS seam:** `server.New(cfg)` reads a client-origin lookup from `cfg` (`cfg.SetClientOriginLookup`). The module manifest adds a hook, `clientOriginLookup`, that calls `server.NewClientOriginLookup(pool)` and registers the result on `cfg`. It runs before `server.New`. Consumers regenerate with mfgen and edit no generated code. The hook uses the `server` alias, which every app manifest already imports. The lookup is uncached: one indexed `EXISTS` query on `app_client_origins.origin` per cross-origin request that the registry decides.
- **Not done here:** the wording of `docs/cors.md` is left to the docs task, as this task document says.
