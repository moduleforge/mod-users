# Verify the mod_users Tables a Client App Reads

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Establish, with restricted-role integration evidence, exactly which `mod_users` tables a client app in remote host mode reads once the host-only write routes are unmounted, so the durable docs can state the accurate grant requirement. Current docs say a client app needs no `SELECT` on any `mod_users` table, while app-mfmanager's provisioning grants managed app roles `SELECT` on `credential_kinds`, `users`, `user_identifiers`, `credentials`, `cred_oidc`, `party_authn_policies` and `credential_party_authorizations` and withholds session, secret and OIDC tables. The restricted-role evidence has already shown that `GET /v1/principals/{uuid}/credentials` fails closed with SQLSTATE 42501 under the managed-app grant set, because its detail loading reads `cred_password`, `cred_ssh_key` and `cred_api_key`. DECIDED (user): serve that read for a remote-mode client app through column-limited grants or a `SECURITY DEFINER` projection that excludes every hash, key and secret column, and never grant broad table-level `SELECT` on those three tables to the managed-app role (requirement 6). This task is therefore the evidence test plus that small production change.

## Requirements

1. **Evidence test.** In `api/internal/integration` (extend `remote_reads_integration_test.go` from phase 5 task 001, or a new file with a header case table), drive a remote-mode client app's whole mounted surface under a restricted login role: the authenticator path (a child token on any route), `GET /v1/auth/host`, the remote OIDC boot refresh, `/v1/me` reads (`GET /`, `GET /identifiers`, `GET /credentials`), and every principals and parties read route, with seeded data that makes each query touch its tables (credentials of each kind, an OIDC credential, a party policy, a credential authorization). Role: `USAGE` on `mod_users` and `public`, `SELECT` on public tables as the existing restricted roles do, `EXECUTE` on `mod_users.session_liveness`, `mod_users.owning_party_gate` and `mod_users.access_row_permitted`, and `SELECT` on a given `mod_users` table set.
2. **Minimal set.** Run the surface once with app-mfmanager's set (above) and assert every call succeeds; then, for each table in that set, run with that one table withheld and record which calls fail with SQLSTATE `42501`. Encode the result as a table-driven test: the minimal set serves everything, and withholding each member breaks a named route (so the test fails if a table becomes unnecessary or a new one becomes necessary). Confirm no call needs `oidc_config`, `oidc_providers`, `app_client_origins`, any session table, `auth_challenges` or `auth_signing_keys`.
3. **Align the test role sets.** Remove `oidc_config` from `appRoleTables` (`api/internal/integration/definer_liveness_integration_test.go`) and make the parity suite's client-app role use the verified set, so every restricted-role suite matches the decided grants. Keep `remote_boot_integration_test.go`'s no-table-grant proof.
4. **Record the evidence** in this task document's status: the verified minimal `SELECT` set, and for each table the route or code path that reads it (for example `credentials` and `cred_oidc` by `GET /v1/me/credentials` and `GET /v1/principals/{uuid}/credentials`). The docs task consumes it.
5. Commits end with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.
6. **Credentials read for a client app (decided).** Make `GET /v1/principals/{uuid}/credentials` succeed under the managed-app restricted role without any `SELECT` on `cred_password`, `cred_ssh_key` or `cred_api_key`, and without exposing any hash, key or secret column. Preferred shape: a `SECURITY DEFINER` function in the static baseline `model/migrations/sql/0100_baseline.sql`, following the pattern of the existing definer functions (`session_liveness`, `owning_party_gate`, `access_row_permitted`: explicit `search_path`, `EXECUTE` revoked from `PUBLIC` and granted deliberately), returning only the non-secret credential-detail metadata the route renders; or column-limited `SELECT` grants if the grants are provisioned in this repo's baseline and that is simpler. Choose one, state why in a comment, and change the query and service code to use it (edit `model/queries/*.sql`, run `cd model && sqlc generate`, commit `model/db/`). No new migration file and no data migration. The route's response shape for the host (full-privilege) mode must not change. Add an integration test: under the verified restricted role (with `EXECUTE` on the new function only, no secret-table grant) the route succeeds and the response contains no hash or key material; the minimal-set table-driven test (requirement 2) includes the new function in the role definition. Record in this document's status exactly which grants the managed-app role needs (the `SELECT` table set plus the `EXECUTE` function) because app-mfmanager's grants reconciliation consumes it.

## Validation

- `make build.api`, `make test`, `make lint` pass.
- Integration suites pass on an ephemeral `postgres:16` container (unique name, Docker-assigned port, never 5433; command in the [plan overview](../overview.md#validation-for-every-implementation-task)).
- `grep -n "oidc_config\|oidc_providers" api/internal/integration/definer_liveness_integration_test.go` finds no grant of either table.
- `cd model && sqlc generate` leaves no diff after commit; `ls model/migrations/sql/` still lists only `0100_baseline.sql`.
- `git diff --stat` (excluding `plan/`) touches only `api/internal/integration/`, `model/migrations/sql/0100_baseline.sql`, `model/queries/`, `model/db/` and the principals credentials service and handler code under `api/internal/`. If another route turns out to need a table outside app-mfmanager's set, stop and report it rather than widening grants; never grant `SELECT` on `cred_password`, `cred_ssh_key` or `cred_api_key`.

## References

- [Code survey notes](../notes/code-survey.md#client-app-grants-g).
- app-mfmanager `api/pgownership/moduleschema.go` and `docs/architecture/managed-app-foundation-access.md` (sibling repo) — the provisioned grant set.

## Status

Outcome: succeeded (2026-12-04). `make build.api`, `make test`, `make lint` pass; `./internal/authz/...`, `./internal/config/...` and `./internal/integration/...` pass on an ephemeral postgres:16 container. `ls model/migrations/sql/` lists only `0100_baseline.sql`; `sqlc generate` leaves no diff after commit; the grep for the OIDC tables in the definer-liveness test finds nothing.

Production change (requirement 6): `mod_users.credential_safe_details(BIGINT) RETURNS JSONB`, a SECURITY DEFINER function in `model/migrations/sql/0100_baseline.sql` (pinned search_path, EXECUTE revoked from PUBLIC), returns the non-secret per-kind columns (password identifier_id, ssh key_type/public_key/fingerprint, api client_id) of a principal's active passwords, active ssh keys and unrevoked api keys. Chosen over column grants because the baseline issues no GRANT. It returns JSONB because sqlc cannot generate typed rows for a set-returning function. `model/queries/credentials.sql` replaces `ListSSHKeysByPrincipal` and `ListAPIKeysByPrincipal` with `CredentialSafeDetails`; `CredentialService.List` (`api/internal/service/credential_service.go`) decodes it. `GET /v1/principals/{uuid}/credentials` and `GET /v1/me/credentials` share that list; host-mode bodies are unchanged (asserted equal to the client app's body).

Evidence (restricted role, search_path mod_mfmanager,public, tests in `api/internal/integration/client_app_table_reads_integration_test.go`). Verified managed-app grants:

- `SELECT` on mod_users: `users`, `user_identifiers`, `credentials`, `cred_oidc`, `party_authn_policies`, `credential_party_authorizations`, plus `credential_kinds` (granted by app-mfmanager, but no mounted call reads it: withholding it breaks nothing).
- `EXECUTE` on `mod_users.session_liveness(UUID, UUID, UUID)`, `mod_users.owning_party_gate(BIGINT, BIGINT, BIGINT, BIGINT, BIGINT)`, `mod_users.access_row_permitted(BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BOOLEAN)` and the new `mod_users.credential_safe_details(BIGINT)`.
- No `SELECT` on `cred_password`, `cred_ssh_key`, `cred_api_key`, `oidc_config`, `oidc_providers`, `app_client_origins`, any session table, `auth_challenges`, `auth_signing_keys`, `host_session_cookies`, `cred_email_otp`, `cred_anon` (asserted 42501).

Table to calls that break (42501 on that table) when it alone is withheld:

- `users`: authenticator liveness path, `GET /v1/me/`, `/v1/me/identifiers`, `/v1/me/credentials`, `GET /v1/principals`, `/v1/principals/{uuid}`, `/v1/principals/{uuid}/credentials`, `/v1/parties/{party_uuid}/profiles`, `/authn-policy`, `/credential-authorizations`.
- `user_identifiers`: the same ten calls.
- `credentials`: `GET /v1/me/credentials`, `GET /v1/principals/{uuid}/credentials`, `GET /v1/parties/{party_uuid}/credential-authorizations`.
- `cred_oidc`: `GET /v1/me/credentials`, `GET /v1/principals/{uuid}/credentials`.
- `party_authn_policies`: `GET /v1/parties/{party_uuid}/authn-policy`.
- `credential_party_authorizations`: `GET /v1/parties/{party_uuid}/credential-authorizations`.
- `credential_kinds`: none.
- EXECUTE on `credential_safe_details`: `GET /v1/me/credentials`, `GET /v1/principals/{uuid}/credentials`.
- `GET /v1/auth/host` and the remote OIDC boot refresh need no mod_users table.

Test role sets aligned: `appRoleTables` no longer lists `oidc_config`; `definerEntryPoints` includes `credential_safe_details`; every restricted pool connects with `options=-c search_path=mod_mfmanager,public`; `remote_reads_integration_test.go` no longer grants the three secret tables; `remote_boot_integration_test.go` is unchanged.

Docs left for the docs tasks: durable docs still describe two DEFINER functions and say a client app needs no mod_users SELECT.
