# Count Only Unarchived Apps' Origins When Deciding Host Cookie Issuance

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses finding `lk0f`, recorded in this plan's `plan/findings.yaml`. The host cookie issuance check at sign-in counts a registered client origin even when the app that owns it is archived, so a host whose only client apps are archived still issues a host session cookie. The predicate `AnyAppClientOriginRegistered` must count only origins whose owning app is live.

The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop (implement, validate, review, and merge into the plan branch like any other task in this plan).

Likely files, as hints rather than an exhaustive list:

- `model/migrations/sql/0100_baseline.sql`
- `model/queries/app_client_origins.sql`
- `model/db/app_client_origins.sql.go`
- `api/internal/service/host_cookie.go`
- `api/internal/integration/host_cookie_integration_test.go`
- `docs/architecture/sessions-and-tokens.md`

## Requirements

1. `AnyAppClientOriginRegistered` (or its replacement) counts only origins whose owning app's `public.entities` row has `archived_at IS NULL`. Implement this as a `SECURITY INVOKER` `mod_users` SQL function with a pinned `search_path`, placed alongside `app_client_origin_is_live`. Define it only in the static baseline `model/migrations/sql/0100_baseline.sql`, and drop it in that file's down section.
2. Regenerate the sqlc output in `model/db` from `model/queries` (for example `model/db/app_client_origins.sql.go`). Do not hand-edit generated files.
3. Behavior after the change:
   - A host whose only client apps are archived issues no host cookie at sign-in.
   - A host with at least one unarchived client app that has a registered origin still issues the host cookie.
4. Update `docs/architecture/sessions-and-tokens.md`, the sentence describing issuance "only while the host serves authorize for client apps" (around line 218), so it states that the registered origin must belong to an unarchived app. Update the comment above `issueHostCookieInTx` in `api/internal/service/host_cookie.go` the same way.
5. Durable docs and code comments describe the current model only. Do not use phrases such as "deviation", "exception", "previously", "used to", "no longer", "replaces", or "formerly" in the updated text.

## Validation

1. Add or extend the Postgres integration test in `api/internal/integration/host_cookie_integration_test.go` using the existing harness, which runs an ephemeral `postgres:16` container with a unique container name. Do not use port 5433. The test archives the only client app and asserts that a same-origin JSON sign-in receives no `Set-Cookie` header and creates no `host_session_cookies` row. The same test, with the app unarchived, asserts that the sign-in receives a `Set-Cookie` header and creates one row.
2. Run `make test`, `make lint`, and the integration suites, and confirm they pass. Do not add new scripts or Makefile targets.

## References

- Finding `lk0f` in this plan's `plan/findings.yaml`: the archived-app predicate `AnyAppClientOriginRegistered` still counts origins of archived apps when deciding host cookie issuance.

## Status

Outcome: succeeded (2026-12-01). Added `mod_users.any_app_client_origin_is_live()` (SECURITY INVOKER, pinned search_path) to the baseline with its down-section drop; `AnyAppClientOriginRegistered` now calls it; sqlc regenerated; the sessions-and-tokens doc and the `issueHostCookieInTx` comment updated; integration test `TestHostCookie_ArchivedClientAppsServeNoAuthorize` added. `make test`, `make lint` and the integration suites pass on an ephemeral postgres:16 container.
