# Remove Secret And Unused Table Access From Client App Role Grants

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses findings 12Fo, KR4f, 3HSU, and U6fN of this plan. It makes the client-app role grant set least privilege: remote-mode boot stops reading `oidc_providers.client_secret`, the documented and test-role grants drop `mod_users.app_client_origins` and table-level `oidc_providers` SELECT, and the shipped docs state the grant set identically, with the `access_row_permitted` grant described as precautionary. The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop.

## Metadata

tier: opus-med
security_review: required

## Requirements

1. In remote host mode (AUTH_HOST_URL set), the boot path (config.LoadMergedProviders and OIDCConfigHandler.RefreshState) reads no oidc_providers.client_secret value. Either add a sqlc query in model/queries that selects only the non-secret columns, used when RemoteHost() != nil, or skip provider loading in remote mode if the client app needs none of it. Do not change the baseline schema. Regenerate model/db with sqlc and never hand-edit it.
2. The documented client-app grant set is least privilege. It is EXECUTE on owning_party_gate, session_liveness and access_row_permitted, SELECT on mod_users.oidc_config, and, only if requirement 1 still reads oidc_providers, a column-level SELECT on oidc_providers that leaves out client_secret. It never includes mod_users.app_client_origins (remote mode never reads it) or table-level SELECT on oidc_providers.
3. README.md:66, docs/architecture/sessions-and-tokens.md:112 and docs/consumer-upgrade-notes.md:156 state the grant set from requirement 2 identically. Remove the clause saying the authenticator's audience classification reads the registry, and say a client app's role needs no access to the client-origin registry or to OIDC client secrets.
4. The grants paragraph in docs/architecture.md (Operational requirements for composing hosts, and the SECURITY DEFINER bullet) lists the full grant set, including the SELECT grants. It states that the two DEFINER functions have EXECUTE revoked from PUBLIC and fail without the grant, while access_row_permitted (SECURITY INVOKER) is not revoked from PUBLIC, so its grant is precautionary. Make the same precautionary wording consistent in sessions-and-tokens.md:112 and consumer-upgrade-notes.md:156.
5. appRoleTables in api/internal/integration/definer_liveness_integration_test.go matches the documented grant set: drop app_client_origins, and replace the table-level oidc_providers grant with the column-level one or drop it. The restricted-role tests still pass with that reduced grant set.
6. A restricted-role assertion (in TestSecurityMatrix_RestrictedRole or the definer liveness test) shows that `SELECT client_secret FROM mod_users.oidc_providers` fails with SQLSTATE 42501 for the managed-app role, and that a remote-mode boot under that role succeeds.
7. Durable docs describe the current model only. Use no history phrasing (deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly) and no plan, phase, task or finding ids.

## Validation

1. `make lint` and `make test` pass.
2. The integration suites covering definer liveness, the security matrix and remote-mode boot pass on ephemeral, uniquely named postgres:16 containers through the existing harness. Never use the shared Postgres on port 5433. Add no new scripts or Makefile targets.
3. grep finds no app_client_origins in the client-app grant sentences of README.md, docs/architecture/sessions-and-tokens.md, docs/consumer-upgrade-notes.md or docs/architecture.md, and no table-level oidc_providers SELECT requirement.
4. `grep -nE 'deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly'` on the edited lines returns nothing new.
5. The project's link-chain check passes.

## References

- Finding 12Fo: a finding in this plan's `plan/findings.yaml`.
- Finding KR4f: a finding in this plan's `plan/findings.yaml`.
- Finding 3HSU: a finding in this plan's `plan/findings.yaml`.
- Finding U6fN: a finding in this plan's `plan/findings.yaml`.

## Status

Outcome: succeeded (2026-12-01).

- Requirement 1 took the skip option: a client app (remote host mode) merges the env provider registry alone through the new `config.MergeEnvProviders`, in `api/cmd/server/main.go` and in `OIDCConfigHandler.RefreshState` (via `mergedProviders`) and `ApplyDBOverridesToOAuth` (which only refreshes state on a client app). No sqlc query or `model/db` change was needed, so the documented grant set carries no `oidc_providers` grant at all.
- Grant set (README.md, docs/architecture.md, docs/architecture/sessions-and-tokens.md, docs/consumer-upgrade-notes.md): `EXECUTE` on `owning_party_gate`, `session_liveness`, `access_row_permitted` (precautionary, `PUBLIC` keeps `EXECUTE`), `SELECT` on `oidc_config`; no access to the client-origin registry or OIDC client secrets.
- Tests: `appRoleTables` drops `oidc_providers` and `app_client_origins` (api/internal/integration/definer_liveness_integration_test.go); `TestSecurityMatrix_RestrictedRole` asserts 42501 on `SELECT client_secret FROM mod_users.oidc_providers` and on `app_client_origins`, and composes a remote-mode stack over the role (api/internal/integration/auth_host_security_integration_test.go); unit tests in api/handlers/remote_host_test.go and api/internal/config/provider_merge_test.go.
- Validation: `make lint` and `make test` pass; the authz, config and integration suites pass on a throwaway postgres:16 container; grep checks clean; link-chain check shows no broken link in the edited docs and no plan links; plan-provenance check clean.
