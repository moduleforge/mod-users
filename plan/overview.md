# Auth Host Hardening Decisions (mod-users slice)

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This is a federated follow-on plan, auth-host-hardening-decisions, spanning docs-mf-standards, mod-core, mod-users, app-mfmanager and app-mftodo, in that dependency order. It implements user decisions on open items left by the completed managed-login-auth-host plan (mod-users as first-party authorization host; client apps in remote host mode via AUTH_HOST_URL). The decided changes: (a) in remote host mode, mod_users-writing business routes (principal disable/credentials, party profiles/managed-users/authn-policy/credential-authorizations/confinements, profile PATCH) are unmounted (404) in mod-users; (b) a delegated child session acts as the host token's profile (nullable profile column on the login_handoff challenge in the baseline SQL); (c) a failed bearer on POST /v1/session/authorize answers 401 unauthenticated; (d) the host refuses direct sign-in (password, email code, register, OIDC, guest) for registered client-app slugs; (e) a handoff redemption refused for a gate or liveness reason spends the code; (f) core error code rate_limited maps to HTTP 429 (optional Retry-After), returned by the rate-limited authorize/handoff/token routes; (g) doc corrections (CORS allow-list = origins of unarchived apps; remote-mode client apps need no access to oidc_config/oidc_providers and the accurate mod_users SELECT statement; stale app-mftodo 8080 claims in app-mfmanager). Out of scope: party owner login grant actor group, integration-test fail-closed (:5433) work, mod-authz/mod-core/mod-tasks/mod-tags pin bump decisions, authorize-page client-side redirect hardening, published-image.md. Standing rules: test system, no backward compat or data migration; schema only in static baseline files; no new scripts/Makefile targets; never touch Postgres on :5433; never hand-edit pin SHAs (use the repo's own pin/submodule update targets); durable docs describe the current model only (banned-phrase grep: deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly), no plan/finding/phase citations in durable docs; commits end with a blank line then 'Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>'.

This project's slice is mod-users, third in dependency order and the largest. Upstream already planned: docs-mf-standards phase 1 (`architecture/auth-host-design.md` states decisions a-g and the `rate_limited` row) and mod-core phases 2-3 (`apiresp.ErrRateLimited` mapped to 429, and `apiresp.RateLimited(retryAfter time.Duration) error`, which sets `Retry-After` in whole seconds rounded up). This slice implements decisions a-f in mod-users code and tests, verifies the client-app grant surface (g), and rewrites mod-users' durable docs to the decided model. app-mfmanager and app-mftodo slices follow and consume this slice's manifest and facade changes.

### Clarified instructions

What must change, per decision (the code survey in [code survey notes](./notes/code-survey.md) gives the file-level detail):

1. **(a) Remote-mode route surface.** With `AUTH_HOST_URL` set, `RegisterPrincipalRoutes`, `RegisterPartyRoutes` and `RegisterProfileRoutes` mount only the read routes. Unmounted (404): `POST /v1/principals/{uuid}/disable`, `POST /v1/principals/{uuid}/enable`, `POST /v1/principals/{uuid}/credentials/api-keys`, `POST /v1/principals/{uuid}/credentials/ssh-keys`, `DELETE /v1/principals/{uuid}/credentials/{credential_uuid}`, `POST /v1/parties/{party_uuid}/profiles`, `POST /v1/parties/{party_uuid}/managed-users`, `PUT /v1/parties/{party_uuid}/authn-policy`, `PUT`/`DELETE /v1/parties/{party_uuid}/credential-authorizations/{credential_uuid}`, `PUT`/`DELETE /v1/parties/{party_uuid}/confinements/{credential_uuid}`, `PATCH /v1/profiles/{uuid}`. Mounted reads: `GET /v1/principals`, `GET /v1/principals/{uuid}`, `GET /v1/principals/{uuid}/credentials`, `GET /v1/parties/{party_uuid}/profiles`, `GET /v1/parties/{party_uuid}/authn-policy`, `GET /v1/parties/{party_uuid}/credential-authorizations`. The gating follows the existing `MeHandler`/`SessionHandler` pattern (a `remote *config.RemoteHost` on the handler, set from the manifest's `expr:cfg.Auth.RemoteHost()`). No party-profile `DELETE` route exists today; nothing is added.
2. **(c) Authorize 401.** Every failure to verify a presented bearer on `POST /v1/session/authorize` (missing or malformed header value, invalid or expired token, not-live session, unavailable profile) answers `401` with `error.code` `unauthenticated`, with no cookie fallback. Other routes keep the shared middleware codes.
3. **(b) Child acts as the host token's profile.** The `login_handoff` challenge carries the profile `DelegateInTx` gated and observed the child as (a new nullable column on `mod_users.auth_challenges` in `0100_baseline.sql`, edited in place). `ExchangeHandoff` lands on that profile when it is still available (and admitted by the app gate), else on the landing chain. The cookie-path confirmation names that profile; the host GUI's authorize page shows it beside the account.
4. **(d) No direct sign-in for client apps.** Password login, email-code verify, register and guest sign-in naming an app that has registered client origins (an unarchived app with a row in `mod_users.app_client_origins`) are refused before any credential is verified, consumed or created; no session row and no host cookie result. OIDC sign-in carries no app today: a test pins that its session has the host audience. Client-credentials tokens naming an app are unaffected (peers need them).
5. **(e) Single-use handoff code.** A redemption whose verifier is correct but which is refused for a gate or liveness reason commits the consumption before returning the refusal. Internal errors still roll back.
6. **(f) `rate_limited`.** Authorize's per-session limit answers through `apiresp.RateLimited` with a `Retry-After` hint. The handoff and token routes, which have no rate limit today, gain the limits the auth host design contract requires (see the scope note in [Current status](#current-status)).
7. **(g) Docs.** Verify, with restricted-role integration evidence, which `mod_users` tables a remote-mode client app reads, then rewrite `README.md`, `docs/architecture.md`, `docs/consumer-upgrade-notes.md`, `docs/architecture/sessions-and-tokens.md`, `docs/mod-users-spec.md` and `docs/cors.md` to the decided model.

What must not change: the host's own route surface; the singleton route surface; the session-route and `/v1/me` remote gating already in place; client-credentials minting; the OIDC handoff flow's verifier semantics; error codes on routes other than authorize; any mod-authz, mod-tasks or mod-tags pin.

Success criteria: `make build.api`, `make test`, `make lint` pass; the integration suites (`./internal/authz/...`, `./internal/config/...`, `./internal/integration/...`) pass on an ephemeral `postgres:16` container with a unique name and its own port (never 5433); every decision has a pinning test; durable docs state the current model with no banned phrase and no plan citation. No nested `migrationcontract` test exists in this repo (verified by `find`), so that check is not applicable.

## Current status

The plan starts at phase 4 (the federated numbering reserves 1-3 for upstream slices). Preconditions:

- Phase 4's pin task is a manager action, run after the docs-mf-standards and mod-core slices merge and are pushed to their `origin/main`. Until then, local builds float against the sibling `mod-core` checkout through `api/go.mod`'s `replace` directives, so phases 5 and 6 (which do not use the new helper) can run regardless. Phase 7 needs `apiresp.RateLimited` present in the sibling `mod-core` checkout.
- Phase 7 task 002 is a scope expansion surfaced by the code survey: the auth host design contract states that handoff and token are rate-limited per client IP (and per code or lineage), but mod-users implements no such limit. The task builds them so the `rate_limited` decision has routes to apply to. The manager confirms this scope with the user; if declined, remove the task and record the gap as a finding.
- Phases 5-6 change the `NewPrincipalsHandler` and `NewPartiesHandler` signatures (facade and manifest). The app-mfmanager and app-mftodo slices regenerate their composition roots after this slice merges.

## Overview

Six phases, numbered 4-9. Security-sensitive tasks are marked; their phase gates warrant a security review.

### Phase 4 — Upstream pins

- `001-bump-mf-standards-and-mod-core-pins` (`haiku-med`, manager-run): bump the `docs/mf-standards` submodule with docs-mf-standards' `propagate-to-consumers.sh --consumers mod-users` (or the equivalent submodule update to `origin/main`), and the `mod-core` pin with `make pins.update REPOS="mod-core"`. No mod-authz, mod-tasks or mod-tags bump.

### Phase 5 — Remote-mode route surface and authorize 401

- `001-unmount-host-write-routes-remote` (`sonnet-high`, security-sensitive): handler `remote` gating, facade and manifest args, dev server and integration harness wiring, registrar tests, parity route-surface assertion, and a restricted-role integration test proving the read routes serve on a client app.
- `002-authorize-bearer-failure-unauthenticated` (`sonnet-med`, security-sensitive): a bearer-failure writer for the authorize gate; unit and integration assertions.

Both tasks are parallel-eligible (disjoint files).

### Phase 6 — Handoff and sign-in hardening

- `001-child-acts-as-host-token-profile` (`sonnet-high`, security-sensitive): baseline column, sqlc, challenge issue and consume, `ExchangeHandoff` preference with fallback, authorize page profile line, tests.
- `002-refuse-direct-sign-in-client-apps` (`opus-med`, security-sensitive, review required): one sign-in app resolver that refuses client apps, used by every direct sign-in entry point, plus a defence-in-depth check at session creation; rework the security matrix to obtain client-audience tokens through authorize and handoff; refusal cases per sign-in method.
- `003-spend-code-on-refused-redemption` (`opus-med`, security-sensitive, review required): commit consumption on every refused redemption; matrix steps.

001 and 002 are parallel-eligible. 003 depends on 001 (both rewrite `ExchangeHandoff`) and runs after it.

### Phase 7 — Rate-limited auth host routes

- `001-authorize-rate-limited-helper` (`sonnet-med`): authorize answers `apiresp.RateLimited(hint)`; the limiter reports the time left in its window.
- `002-handoff-token-rate-limits` (`opus-high`, security-sensitive, review required, scope to confirm): per-client-IP limits on handoff and token, per-code on handoff, per-lineage failed-attempt limit on token, bounded storage, trusted front-door proxy configuration, documented secure defaults, all answering `rate_limited`.

002 runs after 001 (it reuses the limiter shape 001 touches).

### Phase 8 — Client-app grants evidence and durable docs

- `001-verify-client-app-table-reads` (`sonnet-med`): restricted-role integration evidence of the minimal `mod_users` SELECT set for a remote-mode client app; align the test role sets (no `oidc_config`, no `oidc_providers`).
- `002-update-durable-docs` (`sonnet-med`): rewrite README, architecture, consumer upgrade notes, sessions and tokens, spec, CORS and openapi prose to the decided model, using 001's evidence.

002 depends on 001.

### Phase 9 — Documentation updates

- `001-update-architecture-docs` (`sonnet-high`): architecture-conformance review of `docs/architecture.md` and `docs/mod-users-spec.md` against the implemented changes.

## Validation for every implementation task

`make build.api`, `make test`, `make lint` from the task worktree (after `make preflight`, which links siblings and initializes the submodule), and the integration suites on an ephemeral container, per AGENTS.md "Integration tests against a throwaway Postgres", with a unique container name and a Docker-assigned host port (`-p 127.0.0.1::5432`), never 5433:

```sh
name="mod-users-integ-$(openssl rand -hex 4)"
docker run -d --rm --name "$name" -e POSTGRES_USER=users -e POSTGRES_PASSWORD=users \
  -e POSTGRES_DB=postgres -p 127.0.0.1::5432 postgres:16
port="$(docker port "$name" 5432/tcp | head -1 | sed 's/.*://')"
until docker exec "$name" pg_isready -U users; do sleep 1; done
make -C model compose
(cd api && AUTHZ_DEV_PG_HOST=127.0.0.1 AUTHZ_DEV_PG_PORT="$port" \
   go test -tags=integration -p 1 -count=1 ./internal/authz/... ./internal/config/... ./internal/integration/...)
docker rm -f "$name"
```
