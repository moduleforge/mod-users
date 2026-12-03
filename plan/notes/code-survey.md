# Code Survey

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

File-level findings from the planning survey of mod-users (plan worktree HEAD `36348a63`), one section per decision, so task agents start from verified locations. Line numbers drift; symbols are authoritative.

## Remote-mode route gating (a)

- Existing pattern: `RegisterSessionRoutes` (`api/internal/handlers/session/handler.go`) returns early when `h.remote != nil`; `RegisterMeRoutes` (`api/internal/handlers/me/handler.go`) mounts only `GET /`, `GET /identifiers`, `GET /credentials` in remote mode. Both handlers take `remote *config.RemoteHost` in their constructor, wired in `moduleforge.module.yaml` as `expr:cfg.Auth.RemoteHost()`.
- `RegisterPrincipalRoutes` (`api/internal/handlers/principals/handler.go`): `GET /`, `GET /{uuid}`, `POST /{uuid}/disable`, `POST /{uuid}/enable`, `GET /{uuid}/credentials`, `POST /{uuid}/credentials/api-keys`, `POST /{uuid}/credentials/ssh-keys`, `DELETE /{uuid}/credentials/{credential_uuid}`. `NewPrincipalsHandler(users)` takes no remote.
- `RegisterPartyRoutes` and `RegisterProfileRoutes` (`api/internal/handlers/parties/handler.go`): `GET`/`POST /{party_uuid}/profiles`, `POST /{party_uuid}/managed-users`, `GET`/`PUT /{party_uuid}/authn-policy`, `GET /{party_uuid}/credential-authorizations`, `PUT`/`DELETE .../credential-authorizations/{credential_uuid}`, `PUT`/`DELETE .../confinements/{credential_uuid}`, and `PATCH /v1/profiles/{uuid}`. `NewPartiesHandler(profiles, policy)` takes no remote. There is no party-profile `DELETE` route.
- `EnablePrincipal` (`api/internal/service/principal_admin.go`) writes mod-core's `public.principals` (`ClearPrincipalDisabled`), not `mod_users`; `disablePrincipalInTx` revokes sessions (`mod_users.sessions`).
- Constructor callers to update: `api/cmd/server/main.go` (`principals.NewPrincipalsHandler`, `parties.NewPartiesHandler`), the facade `api/handlers/handlers.go`, the manifest `principalsHandler`/`partiesHandler` entries, and the integration harness `composeStack` (`api/internal/integration/harness_integration_test.go`).
- Tests to extend: `api/internal/handlers/session/remote_test.go` (`TestRegisterSessionRoutesRemoteHostMountsNothing`) is the model; `api/internal/handlers/me/remote_test.go`; the parity suite `TestAuthHostParity_RouteSurface` (`api/internal/integration/auth_host_parity_integration_test.go`), whose client app `newClientApp` runs as a restricted role, and its `sessionWritingRoutes`/`clientAppSessionRoutes` lists.
- The GUI calls none of the unmounted routes (`grep` over `gui/src` finds no caller).

## Authorize bearer failure (c)

- `hostSessionGate` (`api/internal/handlers/session/host_session.go`) sends a bearer request through `requireBearer` -> `localauth.NewRequireSessionAuth` -> `requireAuth` -> `writeAuthError` (`api/internal/auth/middleware.go`), which answers `401 unauthorized` (missing or malformed header, invalid token), `401 users.session_revoked`, `401 users.profile_unavailable`, the step-up action, or `500`.
- Existing matrix steps "revoked host session: 401" and "expired host session: 401" in `TestSecurityMatrix_DelegationSources` (`api/internal/integration/auth_host_security_integration_test.go`) assert only the status.
- The host GUI (`gui/src/components/authorize-page.tsx`) treats any `401` from authorize as "show LoginForm", so no GUI change is needed.

## Child profile (b)

- `mod_users.auth_challenges` (`model/migrations/sql/0100_baseline.sql`, `CREATE TABLE mod_users.auth_challenges`) has no profile column. Queries: `model/queries/challenges.sql` (`CreateChallenge`, `CreateChallengeWithCooldown` via `mod_users.create_challenge_with_cooldown`, the consume queries).
- `DelegateInTx` (`api/internal/service/delegation.go`) computes the acting profile in `gateDelegation` (host token's `ActingProfileUUID` when available, else the landing chain, else the first available view) and returns it as `Delegation.Profile`, then calls `s.challenges.IssueTokenInTx` with no profile.
- `ExchangeHandoff` (`api/internal/service/session_flows.go`) consumes via `ConsumeTokenInTx` and runs `s.land` with only the credential and user defaults. `landingInput.requestedProfileUUID` replaces the chain entirely (no fallback), so the preference needs its own fallback logic.
- The cookie-path confirmation (`AuthorizePreview`, `api/internal/service/host_cookie.go`) already returns `account.profile` = `Delegation.Profile`. The authorize page shows the email, else the profile name (`gui/src/components/authorize-page.tsx`, "The account line of the confirmation prompt").
- OIDC sign-in codes (`api/internal/handlers/auth/oidc_flows.go`) also issue `login_handoff` challenges; they carry no profile and keep the landing chain.

## Direct sign-in for client apps (d)

- `SessionService.ResolveApp` (`api/internal/service/session_flows.go`) resolves an app slug (unknown or archived: `400 users.app_unknown`). Callers: `signIn` (password and email-code login, device-token guest login) and the handlers `api/internal/handlers/auth/register.go` and `anonymous.go`. All of them create sessions through `StartSessionInTx` -> `createSessionRow` (`api/internal/service/session_service.go`). OIDC sign-in uses `CreateSessionInTx` with no `AppID`; bootstrap uses `StartSessionInTx` with no `AppID`.
- "Registered client app": an unarchived app with at least one `mod_users.app_client_origins` row (`ListAppClientOrigins`). `isHostAudienceSession` (`api/internal/service/host_cookie.go`) uses the same test.
- The security matrix's "token whose audience is a client app: refused" step (`TestSecurityMatrix_DelegationSources`) obtains its client-audience token with `env.loginRaw(..., {"app": c.slug})`; other integration tests may do the same (grep `"app":` in `api/internal/integration`).
- Client-credentials minting with `app` (`session_flows.go`, the `AppSlug` of the client-credentials input) is a separate path and stays.

## Refused redemption (e)

- `ExchangeHandoff` returns `nil` from the transaction only for a verifier mismatch (`spent = true`); a later `ErrSessionRevoked` or `ErrAppLoginNotGranted` returns an error, so `inTx` (`session_service.go`) rolls the consumption back.
- Matrix step "redemption refused when the grant is removed after authorize" (`TestSecurityMatrix_AccessGate`) does not re-present the code; `TestSecurityMatrix_Codes` covers parent revoked.

## Rate limits (f)

- Only authorize is rate-limited: `sessionLimiter` (`api/internal/service/authorize_limit.go`, fixed one-minute window, bounded LRU), `SessionService.AllowAuthorize`, answered in `api/internal/handlers/session/authorize.go` with a literal `apiresp.WriteJSON(429, {code: "rate_limited"})` (`codeRateLimited`).
- No limiter exists on `POST /v1/auth/handoff` or `POST /v1/auth/token` (`api/internal/handlers/auth/routes.go`), and no client-IP or trusted-proxy helper exists. `api/internal/server/server.go` deliberately omits `chi/middleware.RealIP` because the loopback setup-token endpoint relies on `r.RemoteAddr`.
- The auth host design contract (`docs/mf-standards/architecture/auth-host-design.md`, "Handoff and token rate limits", "Client IP") requires per-client-IP limits on both routes, per-code on handoff, per-lineage failed attempts on token, bounded key storage, and `X-Forwarded-For` trust only from configured front-door proxies.
- `make lint` runs `api/scripts/check-server-error-literals.sh`, which polices literal error-writer calls.

## Client-app grants (g)

- `appRoleTables` (`api/internal/integration/definer_liveness_integration_test.go`) grants the restricted app role SELECT on `users`, `user_identifiers`, `credential_kinds`, `credentials`, `cred_oidc`, `party_authn_policies`, `credential_party_authorizations` and `oidc_config`. `remote_boot_integration_test.go` (`newNoTableGrantPool`) proves the remote boot refresh needs no table grant.
- app-mfmanager's provisioning (`app-mfmanager/api/pgownership/moduleschema.go`, `docs/architecture/managed-app-foundation-access.md`) grants managed app roles SELECT on `credential_kinds`, `users`, `user_identifiers`, `credentials`, `cred_oidc`, `party_authn_policies`, `credential_party_authorizations`, and withholds session, secret and OIDC tables.
- Current doc wording claiming "no SELECT on any `mod_users` table" and "host-only write routes fail with a database permission error": `README.md` "Auth host and client apps", `docs/architecture/sessions-and-tokens.md` "Why the entry points are `SECURITY DEFINER`", `docs/consumer-upgrade-notes.md` "Database grants" bullet, `docs/architecture.md` data-model `SECURITY DEFINER` bullets and D32.

## Pins

- `make pins.update REPOS="mod-core"` rewrites `versions.lock.yaml` from `mod-core`'s `origin/main` (`scripts/update-pins.sh`).
- The `docs/mf-standards` submodule is bumped by docs-mf-standards' `scripts/propagate-to-consumers.sh` (`docs/mf-standards/submodule-propagation.md`), a manager action outside worktree isolation; it reads `origin/main` only.
