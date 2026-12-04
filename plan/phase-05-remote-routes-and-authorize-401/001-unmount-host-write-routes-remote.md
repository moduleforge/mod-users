# Unmount Host-Only Write Routes in Remote Host Mode

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

In remote host mode (`AUTH_HOST_URL` set: a client app), mount only the read routes of the principals, parties and profiles registrars, so the host-only administration writes answer `404` on a client app instead of failing with a database permission error (`500`, SQLSTATE `42501`) under the client app's restricted role. Implementation task; no standard skill. **Security-sensitive** (route surface of a resource server): the phase gate warrants a security review.

## Requirements

1. **Audit.** Read every handler in `api/internal/handlers/principals/` and `api/internal/handlers/parties/` and the service methods behind them. Confirm the write set below and add any other route that writes `mod_users` (directly, or through a service that revokes sessions or writes credentials, users, policies, authorizations or confinements). Record the audit result (route -> tables written) in this task document's status.
2. **Gate the registrars** on a `remote *config.RemoteHost` field, following `MeHandler` (`api/internal/handlers/me/handler.go`): `NewPrincipalsHandler(users, remote)` and `NewPartiesHandler(profiles, policy, remote)`. In remote mode:
   - `RegisterPrincipalRoutes` mounts only `GET /`, `GET /{uuid}`, `GET /{uuid}/credentials`. Not mounted: `POST /{uuid}/disable`, `POST /{uuid}/enable`, `POST /{uuid}/credentials/api-keys`, `POST /{uuid}/credentials/ssh-keys`, `DELETE /{uuid}/credentials/{credential_uuid}`.
   - `RegisterPartyRoutes` mounts only `GET /{party_uuid}/profiles`, `GET /{party_uuid}/authn-policy`, `GET /{party_uuid}/credential-authorizations`. Not mounted: `POST /{party_uuid}/profiles`, `POST /{party_uuid}/managed-users`, `PUT /{party_uuid}/authn-policy`, `PUT`/`DELETE /{party_uuid}/credential-authorizations/{credential_uuid}`, `PUT`/`DELETE /{party_uuid}/confinements/{credential_uuid}`.
   - `RegisterProfileRoutes` mounts nothing (`PATCH /{uuid}` is its only route).
   - Doc comments on each registrar state the remote-mode surface, as `RegisterMeRoutes` does.
3. **Wiring.** Update every constructor caller in the same change: the public facade `api/handlers/handlers.go` (wrapper signatures and doc comments), `moduleforge.module.yaml` (`principalsHandler` and `partiesHandler` gain `- expr:cfg.Auth.RemoteHost() # *config.RemoteHost — nil when this app is its own host`, matching the other entries), `api/cmd/server/main.go`, and the integration harness `composeStack` (`api/internal/integration/harness_integration_test.go`), plus any other test constructor call (`grep -rn "NewPrincipalsHandler\|NewPartiesHandler" api`). The manifest comment block for `/v1/principals`, `/v1/parties` and `/v1/profiles` states the remote-mode surface.
4. **Registrar tests** (unit, no database), modelled on `TestRegisterSessionRoutesRemoteHostMountsNothing` (`api/internal/handlers/session/remote_test.go`): for each registrar, a remote handler's `chi.Walk` yields exactly the read set, and every write route answers `404`; a local handler mounts the full set. Put them beside the existing handler tests (`api/internal/handlers/principals/`, `api/internal/handlers/parties/`).
5. **Parity route surface.** Extend `TestAuthHostParity_RouteSurface` (`api/internal/integration/auth_host_parity_integration_test.go`): the host mounts every write route above, the client app mounts none of them, and the client app still mounts the read routes. Follow the existing `sessionWritingRoutes`/`clientAppSessionRoutes` list style (add a host-only-writes list rather than overloading the session list).
6. **Restricted-role read test.** Add an integration test (new file `api/internal/integration/remote_reads_integration_test.go`, header comment with a case table like the other suites) that composes a client app (`newClientApp`, whose pool connects as the restricted managed-app role: no session-table read, no `mod_users` write), obtains a client-audience child token through authorize and handoff at the host, and calls every mounted read route on the client app (`GET /v1/principals`, `GET /v1/principals/{uuid}`, `GET /v1/principals/{uuid}/credentials`, `GET /v1/parties/{party_uuid}/profiles`, `GET /v1/parties/{party_uuid}/authn-policy`, `GET /v1/parties/{party_uuid}/credential-authorizations`) with seeded data and the grants each needs, asserting `200` and a non-empty body where data exists. Also assert each unmounted write answers `404` on the client app (not `500`). If `newClientApp`'s role grants differ from the managed-app grant set (`users`, `user_identifiers`, `credential_kinds`, `credentials`, `cred_oidc`, `party_authn_policies`, `credential_party_authorizations`; nothing on session, secret or OIDC tables), say so in the status; the grant-set alignment itself is a later task's job.
7. Update `api/openapi.yaml` descriptions of the unmounted operations with one sentence: the route is served by the authorization host and is not mounted on a client app (`AUTH_HOST_URL` set). Prose docs (README, sessions-and-tokens, spec, consumer notes) are a later task; do not edit them here.
8. Commits end with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`. No new scripts or Makefile targets.

## Validation

- `make build.api`, `make test`, `make lint` pass.
- Integration suites pass on an ephemeral `postgres:16` container with a unique name and a Docker-assigned port (command in the [plan overview](../overview.md#validation-for-every-implementation-task)); never port 5433.
- `grep -n "RemoteHost" moduleforge.module.yaml` shows the two new args; `grep -n "remote" api/handlers/handlers.go` shows the new wrapper parameters.
- The new registrar tests fail if any write route is re-mounted in remote mode (check by temporarily removing one guard locally, then restore).
- `git diff --stat` (excluding `plan/`) touches only `api/internal/handlers/{principals,parties}/`, `api/handlers/handlers.go`, `api/cmd/server/main.go`, `moduleforge.module.yaml`, `api/openapi.yaml` and `api/internal/integration/`.

## Metadata

architectural_impact: true

## Assumptions

- `POST /v1/principals/{uuid}/enable` writes only mod-core's `public.principals`, but it is the inverse of disable and belongs with the host-only principal lifecycle, so it is unmounted too. If the audit shows a reason to keep it mounted, report it rather than deciding silently.
- No party-profile `DELETE` route exists; nothing is added.
- The constructor signature change breaks app-mfmanager's and app-mftodo's generated composition roots until they regenerate; their slices of this plan do that.

## References

- [Code survey notes](../notes/code-survey.md#remote-mode-route-gating-a) — registrars, constructor callers, tests to extend.
- `AGENTS.md` Conventions — the facade rule for manifest `constructor:`/`register:` symbols.
- [Auth host design, Host selection](../../docs/mf-standards/architecture/auth-host-design.md#host-selection) — the remote-mode route surface contract.

## Checkpoint hints

- After the registrar gating and its unit tests.
- After the facade, manifest, `main.go` and harness wiring builds.
- After the parity and restricted-role integration tests pass.

## Status

Outcome: succeeded (2026-12-03).

Audit (route -> tables written, all confirmed; no route beyond the task's write set found):

| Route | Writes |
| --- | --- |
| `POST /v1/principals/{uuid}/disable` | `public.principals` (disabled flag); `mod_users.sessions` (principal sessions revoked) |
| `POST /v1/principals/{uuid}/enable` | `public.principals` (flag cleared); no `mod_users` write; unmounted with the disable lifecycle per the assumption |
| `POST /v1/principals/{uuid}/credentials/api-keys` | `mod_users.credentials` and its API-key table (service-account key issue) |
| `POST /v1/principals/{uuid}/credentials/ssh-keys` | `mod_users.credentials` and the SSH-key table |
| `DELETE /v1/principals/{uuid}/credentials/{credential_uuid}` | `mod_users.credentials` (revoke); `mod_users.sessions` (sessions holding it ended) |
| `POST /v1/parties/{party_uuid}/profiles` | `public.profiles`/entities (invite) |
| `POST /v1/parties/{party_uuid}/managed-users` | `mod_users.users`, `user_identifiers`, `credentials`/password table; party profile |
| `PUT /v1/parties/{party_uuid}/authn-policy` | `mod_users.party_authn_policies`; policy confirmations dropped |
| `PUT`/`DELETE .../credential-authorizations/{credential_uuid}` | `mod_users.credential_party_authorizations` |
| `PUT`/`DELETE .../confinements/{credential_uuid}` | `mod_users.credentials` (confinement) |
| `PATCH /v1/profiles/{uuid}` | party profile status; departure cleanup |

Reads kept mounted: principals `GET /`, `GET /{uuid}`, `GET /{uuid}/credentials`; parties `GET .../profiles`, `.../authn-policy`, `.../credential-authorizations`.

Changed: [principals handler](../../api/internal/handlers/principals/handler.go), [parties handler](../../api/internal/handlers/parties/handler.go) and their tests, [facade](../../api/handlers/handlers.go), [main.go](../../api/cmd/server/main.go), [manifest](../../moduleforge.module.yaml), [openapi](../../api/openapi.yaml), and the integration harness, order, parity and new `remote_reads_integration_test.go` suites.

Notes:
- A write sharing a path with a mounted read (`POST .../profiles`, `PUT .../authn-policy`) answers `405`, not `404`: chi's method-not-allowed behavior, the same convention the existing parity test applies to `/v1/me`. Every other unmounted write answers `404`. None reaches a service or the database.
- Grant-set difference: the test role of `newClientApp` holds `SELECT` on all public tables plus `appRoleTables` (the managed-app set plus `oidc_config`). `GET /v1/principals/{uuid}/credentials` also selects `cred_password`, `cred_ssh_key` and `cred_api_key`, which the managed-app grant set lacks; it answered `500` (SQLSTATE `42501`) until the new test granted those three tables to its role. Aligning the grant set (or the route) is a later task's job.
