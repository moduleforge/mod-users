# Verify the mod_users Tables a Client App Reads

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Establish, with restricted-role integration evidence, exactly which `mod_users` tables a client app in remote host mode reads once the host-only write routes are unmounted, so the durable docs can state the accurate grant requirement. Current docs say a client app needs no `SELECT` on any `mod_users` table, while app-mfmanager's provisioning grants managed app roles `SELECT` on `credential_kinds`, `users`, `user_identifiers`, `credentials`, `cred_oidc`, `party_authn_policies` and `credential_party_authorizations` and withholds session, secret and OIDC tables. Test and evidence task; no production code change expected.

## Requirements

1. **Evidence test.** In `api/internal/integration` (extend `remote_reads_integration_test.go` from phase 5 task 001, or a new file with a header case table), drive a remote-mode client app's whole mounted surface under a restricted login role: the authenticator path (a child token on any route), `GET /v1/auth/host`, the remote OIDC boot refresh, `/v1/me` reads (`GET /`, `GET /identifiers`, `GET /credentials`), and every principals and parties read route, with seeded data that makes each query touch its tables (credentials of each kind, an OIDC credential, a party policy, a credential authorization). Role: `USAGE` on `mod_users` and `public`, `SELECT` on public tables as the existing restricted roles do, `EXECUTE` on `mod_users.session_liveness`, `mod_users.owning_party_gate` and `mod_users.access_row_permitted`, and `SELECT` on a given `mod_users` table set.
2. **Minimal set.** Run the surface once with app-mfmanager's set (above) and assert every call succeeds; then, for each table in that set, run with that one table withheld and record which calls fail with SQLSTATE `42501`. Encode the result as a table-driven test: the minimal set serves everything, and withholding each member breaks a named route (so the test fails if a table becomes unnecessary or a new one becomes necessary). Confirm no call needs `oidc_config`, `oidc_providers`, `app_client_origins`, any session table, `auth_challenges` or `auth_signing_keys`.
3. **Align the test role sets.** Remove `oidc_config` from `appRoleTables` (`api/internal/integration/definer_liveness_integration_test.go`) and make the parity suite's client-app role use the verified set, so every restricted-role suite matches the decided grants. Keep `remote_boot_integration_test.go`'s no-table-grant proof.
4. **Record the evidence** in this task document's status: the verified minimal `SELECT` set, and for each table the route or code path that reads it (for example `credentials` and `cred_oidc` by `GET /v1/me/credentials` and `GET /v1/principals/{uuid}/credentials`). The docs task consumes it.
5. Commits end with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

- `make build.api`, `make test`, `make lint` pass.
- Integration suites pass on an ephemeral `postgres:16` container (unique name, Docker-assigned port, never 5433; command in the [plan overview](../overview.md#validation-for-every-implementation-task)).
- `grep -n "oidc_config\|oidc_providers" api/internal/integration/definer_liveness_integration_test.go` finds no grant of either table.
- `git diff --stat` (excluding `plan/`) touches only `api/internal/integration/`. If a route turns out to need a table outside app-mfmanager's set, stop and report it rather than widening grants.

## References

- [Code survey notes](../notes/code-survey.md#client-app-grants-g).
- app-mfmanager `api/pgownership/moduleschema.go` and `docs/architecture/managed-app-foundation-access.md` (sibling repo) — the provisioned grant set.
