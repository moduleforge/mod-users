# Issue The Host Cookie Only On Same-Origin JSON Sign-In Requests

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses finding `eETZ` recorded in this plan's plan/findings.yaml. The work targets the plan branch plan/managed-login-auth-host and lands through the ordinary per-task loop.

## Requirements

1. Every sign-in response that can carry mf_host_session (POST /v1/auth/login, /v1/auth/register, /v1/auth/email-code/verify, /v1/auth/anonymous both branches, /v1/auth/handoff, POST /v1/bootstrap) sets the host cookie only when the request passes the same request checks authorize applies: Sec-Fetch-Site exactly same-origin, or Sec-Fetch-Site absent and Origin equal to the host origin (absent or null Origin fails), and Content-Type application/json.
2. The check has a single implementation shared by the session gate and the sign-in handlers (for example, move passesHostRequestChecks into api/internal/auth beside SetIssuedHostCookie, or make the setter take the host origin and apply the check). No duplicated copy.
3. A request that fails the checks still gets its normal token response, with no Set-Cookie. Bearer API clients and cross-origin client-app handoff are unaffected, and the error precedence order is unchanged.
4. Code comments describe the current behavior only. No new scripts or Makefile targets.
5. The commit message must end with a blank line, then the line `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

1. Handler tests for each listed route: a cross-site text/plain POST carrying valid JSON, a same-site request, a request with no Sec-Fetch-Site and a foreign or null Origin, and a non-JSON content type each produce no Set-Cookie. A same-origin application/json request sets the cookie with the existing attributes.
2. Existing host_session_test.go cases stay green against the moved or shared check.
3. make test and make lint pass. Integration suites pass on an ephemeral uniquely named postgres:16 container (never the shared Postgres on port 5433). mfgen generate, the generated cmd/server build and the nested migrationcontract test pass.
4. Banned-phrase grep (deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly) on added lines returns nothing.

## References

- Finding `eETZ`: a finding in this plan's plan/findings.yaml.

## Status

- **Outcome:** succeeded (2026-12-01).
- **Implementation:** the request checks live once in `auth.PassesHostRequestChecks` ([api/internal/auth/host_cookie.go](../../api/internal/auth/host_cookie.go)). `IssuedHostCookie` carries `HostOrigin` (set by the session service from `SessionConfig.HostOrigin` in [api/internal/service/host_cookie.go](../../api/internal/service/host_cookie.go)), and `SetIssuedHostCookie` sets nothing when the request fails the checks, so every sign-in route (login, register, email-code verify, both anonymous branches, handoff, bootstrap) is gated without handler changes. The session gate ([api/internal/handlers/session/host_session.go](../../api/internal/handlers/session/host_session.go)) calls the same function; its local copy is removed. Error precedence and token responses are unchanged.
- **Tests:** `TestSetIssuedHostCookieAppliesTheRequestChecks` (unit, [api/internal/auth/host_cookie_test.go](../../api/internal/auth/host_cookie_test.go)); `TestHostCookie_SignInRequestChecks` and `TestHostCookie_BootstrapRequestChecks` ([api/internal/integration/host_cookie_integration_test.go](../../api/internal/integration/host_cookie_integration_test.go)) cover every route with cross-site text/plain, same-site, foreign Origin, null Origin, no fetch metadata and no Origin, and same-origin text/plain (token response, no Set-Cookie), plus same-origin JSON and host-Origin JSON (cookie with existing attributes). Existing host-cookie integration sign-ins send same-origin metadata. `TestPassesHostRequestChecks` in host_session_test.go runs against the shared function.
- **Docs:** [docs/architecture/sessions-and-tokens.md](../../docs/architecture/sessions-and-tokens.md) "When it is set" states the sign-in request checks.
- **Validation:** make test, make lint, integration suites (authz, config, integration) on an ephemeral postgres:16 container, mfgen generate (scratch output with the worktree as the mod-users localPath) plus `go build` of the generated cmd/server, the app-mfmanager migrationcontract integration test (scratch modfile pointing mod-users/model at the worktree, own ephemeral postgres:16), banned-phrase grep and the plan-provenance check: all pass.
