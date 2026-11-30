# Definer Liveness And Gate

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Make every SQL entry point that a managed app's database role reaches while serving a request with a session token evaluable without `SELECT` on `mod_users.sessions` or `mod_users.session_factors`, and add the parent-session clause to liveness. Baseline edit in place in `model/migrations/sql/0100_baseline.sql` plus the Go mapping and a restricted-role integration test. Implementation task; security review applies.

## Requirements

1. **`mod_users.session_liveness`** becomes `SECURITY DEFINER` (owned by the migrating role; keep `SET search_path = pg_catalog, pg_temp`; every reference schema-qualified), and adds, beside the impersonation clause and with the same status, `parent_session_ended` when `parent_session_id` is set and the parent is revoked or expired. Under delegation `impersonator_principal_id` stays NULL. Update the function comment, including the "boolean oracle needing a 128-bit session uuid" rationale.
2. **Owning-party gate entry points.** Audit every function an app role calls directly or through generated SQL with a session id: at least `mod_users.owning_party_gate` (called by the Go `Authorizer` prelude in `api/internal/authz/authz.go`) and `mod_users.access_row_permitted` (the row filter of every generated `accessible_*_ids_for_actor`), plus anything else the audit finds (grep the Go code for `mod_users.` function calls and check what an app-mode request path reaches). Make the minimal set of entry points `SECURITY DEFINER` so the nested INVOKER helpers (`session_meets_party_policy`, `session_policy_factors`, `profile_availability`, `session_acr*`) run as the definer inside them. Do not make a helper DEFINER when its entry point already is. Prefer leaving functions only the host calls (writes, `profile_availability` from session views) INVOKER.
3. For each DEFINER function: pinned `search_path`, no dynamic SQL, every argument used only as a value, and a comment stating why it is DEFINER and what it can reveal. State in the header comment of the file that these are the only DEFINER functions and that the role owning `mod_users` owns them. Update the `AGENTS.md` sentence "Every function is `SECURITY INVOKER`" and the matching line in `docs/architecture.md` Data model, which this change falsifies (minimal edit; the docs task describes the model fully).
4. **Delegated children of a dead parent are dead everywhere.** Any other SQL that decides a session is live (for example `session_policy_factors`' choice of the factor session, `profile_availability`) must treat a child whose parent is dead consistently with liveness; factors are read from the child's own rows (they are copies), so no parent indirection is added there.
5. **Go**: `api/internal/auth/authenticator.go` already maps `parent_session_ended`; confirm the mapping answers `401 users.session_revoked` (or the existing equivalent) for a delegated child and add a unit test. Confirm `sessionLivenessSQL` and `credentialLivenessSQL` join only relations a managed app can read (`users`, `user_identifiers`, `public.apps`, `public.entities`); do not add a join on a session table.
6. **Restricted-role integration test** (new file in `api/internal/integration`, for example `definer_liveness_integration_test.go`): create a login role shaped like a managed app (USAGE on `mod_users` and `public`; SELECT on `users`, `user_identifiers`, `credential_kinds`, `credentials`, `cred_oidc`, `party_authn_policies`, `credential_party_authorizations` and the mod-core and mod-authz tables an app reads; no SELECT on `sessions`, `session_factors`, `session_refresh_tokens`, `auth_challenges`; no write on any `mod_users` table; EXECUTE on the functions). As the owner, create a host session P and a delegated child C for an app, with factors copied. As the restricted role, assert: `session_liveness` for C answers `ok`; `owning_party_gate` and `access_row_permitted` evaluate (true and false cases, including a restrictive party) without error; a direct `SELECT` on `sessions` fails with 42501; after revoking P as the owner, liveness for C answers `parent_session_ended`; after expiring P, the same. Run the existing liveness and authorization integration suites unchanged to show the owner path is unaffected. Clean up the role.
7. Do not change any GRANT in the baseline (the baseline issues none; the composing host owns privileges). The test creates its own role.

## Validation

- `grep -n "SECURITY DEFINER" model/migrations/sql/0100_baseline.sql` lists exactly the functions named in the report, each with a `SET search_path = pg_catalog, pg_temp` line.
- The new restricted-role test and every existing integration suite pass against an ephemeral `postgres:16` container per `AGENTS.md` (unique name, removed afterwards).
- `make test` and `make lint` pass (or pre-existing failures are shown unrelated).
- The report lists the audited function set, which became DEFINER and why each other one did not.

## Metadata

architectural_impact: true

## Assumptions

- The previous task's `parent_session_id` column and invariants are merged.
- The migrating role (the owner of `mod_users`) is the role that runs goose in every composing host; MFManager's foundation owner in managed mode.

## References

- [Auth host design note](../notes/auth-host-design.md) — liveness section and the code-verified finding on the owning-party gate.
- `model/migrations/sql/0100_baseline.sql` — `session_liveness` (around L1955-2039), `credential_liveness`, `session_policy_factors` (around L1175), `profile_availability` (around L1559), `session_meets_party_policy` (around L1728), `owning_party_gate` (around L1833), `access_row_permitted` (around L1907).
- `api/internal/auth/authenticator.go` — `sessionLivenessSQL`, `credentialLivenessSQL`, status mapping.
- `api/internal/authz/authz.go`, `api/internal/authz/row_filter.go` — the gate call sites.

## Status

- Outcome: succeeded (2026-11-30).
- DEFINER set (exactly two): `mod_users.session_liveness` and `mod_users.owning_party_gate`, each `SET search_path = pg_catalog, pg_temp`, no dynamic SQL, arguments used only as values, with a comment stating why and what it reveals; the baseline header states these are the only DEFINER functions and that the `mod_users` owner owns them.
- Audited and left INVOKER: `access_row_permitted` (its own body reads no table; it reaches the session tables only through the DEFINER `owning_party_gate`); `session_meets_party_policy`, `session_policy_factors`, `party_policy_gate_for`, `profile_availability`, `profile_availability_for`, `profile_gate_for`, `session_acr*` (helpers of a DEFINER entry point); `credential_liveness`, `credential_profile_availability` (read only tables an app can read; `credential_profile_availability` is also called host-side from session views); `profile_gate`, `profile_availability_excluding`, `holder_policy_mismatch`, `create_challenge_with_cooldown`, `app_client_origin_for_slug` (host-only service paths); trigger functions (write paths, host-only).
- Liveness: `session_liveness` adds `parent_session_ended` for a delegated child whose parent is revoked or expired; `impersonator_principal_id` stays NULL for a child. `session_policy_factors` and `profile_availability` decide no session liveness (they read neither `revoked_at` nor `expires_at`) and a child presents its own copied factor rows, so no SQL change there beyond a comment.
- Go: `parent_session_ended` maps to 401 `users.session_revoked` (unit test `TestRequireAuth_DelegatedChildParentEnded`); `sessionLivenessSQL`/`credentialLivenessSQL` join only `users`, `user_identifiers`, `public.apps`, `public.entities` (unchanged, proven by running the Authenticator over a restricted-role pool).
- Validation: DEFINER grep lists the two functions with pinned search_path; `api/internal/authz`, `api/internal/config`, `api/internal/integration` suites pass on an ephemeral postgres:16 (including the new `TestDefinerLiveness_RestrictedAppRole`); `make test` and `make lint` pass.
- Files: `model/migrations/sql/0100_baseline.sql`, `api/internal/auth/authenticator_test.go`, `api/internal/integration/definer_liveness_integration_test.go`, `AGENTS.md`, `docs/architecture.md`.

## Checkpoint hints

- After the liveness change and its unit test.
- After the gate entry points.
- After the restricted-role integration test.
