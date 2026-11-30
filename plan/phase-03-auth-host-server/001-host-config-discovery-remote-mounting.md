# Host Config Discovery Remote Mounting

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Add the one setting that selects host mode, the public discovery endpoint, and remote-host route suppression, all inside mod-users so a generated `main.go` needs no change. Implementation task; security review applies. Read the host-selection section of `docs/mf-standards/architecture/auth-host-design.md` and the [auth host design note](../notes/auth-host-design.md).

Out of scope: authorize, delegation, CORS, audience policy, the host cookie (sibling tasks).

## Requirements

1. **Config** (`api/internal/config/config.go`, `.env.example`): `AUTH_HOST_URL`, an absolute `https://` origin (plain `http` only for `localhost`/`127.0.0.1` or in `DEPLOY_MODE=local`), no path beyond what the contract doc allows. If the contract doc distinguishes the host's GUI origin from its API base, add the second setting it names; otherwise one value serves both and the authorize URL is `<AUTH_HOST_URL>/auth/authorize`. Expose a single accessor (for example `cfg.Auth.RemoteHost()`), so no other code compares strings.
2. **Config validation** in `Load()`: with `AUTH_HOST_URL` set, refuse to start when `AUTH_ACCEPTED_AUDIENCES` is empty or does not contain the app's own audience (and, if the contract doc says a client app accepts only its own audience, when it names anything else), and when `AUTH_DEFAULT_AUDIENCE` (the app's own slug, which is the discovery `client_id`) is unset or still the module default `mod-users`. Clear error messages naming the variables. Unit tests for each refusal and for the valid case.
3. **`GET /v1/auth/host`** in `api/internal/handlers/auth` (public, behind `requireOIDCConfirmed` like the other `/v1/auth` routes, which is a no-op in remote mode per item 5): local mode `{"mode":"local"}`; remote mode `{"mode":"remote","api_base_url":...,"authorize_url":...,"client_id":...}` exactly as the contract doc spells the fields. `Cache-Control: no-store`. Add it to `api/openapi.yaml` with `security: []`.
4. **Remote-host route suppression**, selected only by the accessor from item 1 and implemented inside the registrars or handlers so generated composition roots stay unchanged:
   - `/v1/auth`: only `GET /host` and `GET /providers` (if the contract doc keeps it; otherwise only `/host`) are mounted; register, login, anonymous, email-code, password-reset, token, handoff and the OIDC start/callback are not mounted (404).
   - `/v1/session`, `/v1/impersonations`: nothing mounted (session operations go to the host).
   - `/v1/me`: only read routes that need no session-table access (for example `GET /v1/me`, `GET /v1/me/profiles`, identifier and credential listing if they read no session table); every write and `GET`/`DELETE /v1/me/sessions*` unmounted. Decide per route by checking what it reads, and list the result in the report.
   - `/v1/oidc-config` write routes and `/v1/bootstrap` (a managed app neither bootstraps nor configures OIDC): unmounted; read-only status routes may stay if the GUI needs them.
   - Principals, parties and profiles routes stay as they are (they are business routes authorized per request); flag any of their handlers that writes `mod_users` or reads a session table, since a managed app's role cannot.
5. **Onboarding gate**: `requireOIDCConfirmed` (`api/internal/auth/require_confirmed.go`) is a pass-through in remote mode, and the boot-time setup-token minting and display do nothing in remote mode. No other behavior changes.
6. **Signing key**: in remote mode mod-users must not need or generate a signing key. Make `Load()` skip the persisted-key bootstrap when `AUTH_HOST_URL` is set and no `JWT_SIGNING_KEY` is supplied, and make sure nothing in remote mode calls the signer; the verifier uses `JWT_VERIFY_PUBLIC_KEYS`. If a manifest-constructed service needs a signer at construction, give it a verify-only path rather than a dummy key, and report what changed.
7. Manifest and facade: any new constructor or register function referenced by `moduleforge.module.yaml` gets its re-export in `api/handlers/handlers.go` in the same change (see `AGENTS.md` Conventions).
8. **Tests**: unit tests for config; handler tests for discovery in both modes; a route-table test per registrar asserting the mounted set in local and in remote mode (remote suppressed routes answer 404, the kept ones answer as before); a test that `requireOIDCConfirmed` passes through in remote mode on an unconfirmed deployment.

## Validation

- `make build.api`, `make test` and `make lint` pass.
- `grep -rn "AUTH_HOST_URL" api/internal --include=*.go` shows the variable read only in `api/internal/config`.
- `grep -n "/v1/auth/host" api/openapi.yaml` matches.
- The report lists the remote-mode route table (mounted and unmounted) and confirms no generated consumer code needs to change.

## Metadata

architectural_impact: true

## Assumptions

- The contract doc is present at `docs/mf-standards/architecture/auth-host-design.md`. If it contradicts this task (field names, routes kept in remote mode), follow the contract doc and report.
- Parallel-eligible with the delegation task; whichever merges second rebases on `moduleforge.module.yaml`, `api/handlers/handlers.go` and `api/openapi.yaml`.

## References

- [Auth host design note](../notes/auth-host-design.md) — host selection, code-verified findings on fixed route mounts.
- `api/internal/config/config.go`, `api/internal/config/signing_key_bootstrap.go`.
- `api/internal/handlers/auth/routes.go`, `api/internal/handlers/session/handler.go`, `api/internal/handlers/me/handler.go`, `api/internal/handlers/impersonation.go`, `api/internal/handlers/oidcconfig_routes.go`, `api/internal/handlers/bootstrap.go`.
- `api/internal/auth/require_confirmed.go`, `moduleforge.module.yaml`, `api/handlers/handlers.go`.

## Checkpoint hints

- After config and validation.
- After discovery.
- After registrar gating and its tests.
