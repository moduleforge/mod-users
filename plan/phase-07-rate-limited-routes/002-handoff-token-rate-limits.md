# Rate-Limit the Handoff and Token Routes

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Implement the handoff and token rate limits the auth host design contract requires ([Host routes and CORS](../../docs/mf-standards/architecture/auth-host-design.md#host-routes-and-cors), the "Handoff and token rate limits" and "Client IP" bullets), all refusing with `429 rate_limited` and a `Retry-After` hint through `apiresp.RateLimited`. mod-users has no limiter on `POST /v1/auth/handoff` or `POST /v1/auth/token` and no client-IP resolution today. **Security-sensitive; review required.** **Scope to confirm:** this task was added because the `rate_limited` decision presumes these routes are rate-limited; the manager confirms with the user before dispatch, and removes the task (recording the gap as a finding) if declined.

## Requirements

1. **Client IP.** A client-IP resolver in `api/internal/auth` or a new small package under `api/internal/`: the connection peer address (`r.RemoteAddr`), unless the peer is a configured front-door proxy, in which case the rightmost `X-Forwarded-For` address that is not a configured proxy (a malformed or absent header falls back to the peer). Configuration: a new `AUTH_TRUSTED_PROXIES` (comma-separated IPs or CIDRs, default empty: trust none) parsed and validated in `api/internal/config/config.go` (startup error on a malformed entry). Do not add `chi/middleware.RealIP` or rewrite `r.RemoteAddr`: the loopback setup-token endpoint relies on it (`api/internal/server/server.go`).
2. **Limits**, each a fixed window with a bounded store (reuse or generalize `sessionLimiter` from `api/internal/service/authorize_limit.go` to string keys; keep expiry plus fixed capacity), each with a documented secure default in config:
   - handoff per client IP (`AUTH_HANDOFF_RATE_LIMIT`, calls per minute);
   - handoff per redemption code, keyed by the code's hash (never the raw code), applied only once the code resolves to an existing challenge or with the bounded store, so attacker-chosen keys cannot grow it;
   - token per client IP (`AUTH_TOKEN_RATE_LIMIT`, every grant type);
   - token per refresh lineage, counting **failed** refresh attempts only (`AUTH_REFRESH_FAILURE_LIMIT`), keyed by the lineage once the presented token resolves to a lineage, so a known lineage id cannot lock out its holder.
   Choose defaults that a single user's normal traffic behind one NAT never reaches and state the reasoning in the config comments. Names above are proposals; keep them unless a clash appears, and report the final names.
3. **Placement.** Apply the limits in the auth handlers (`api/internal/handlers/auth/token.go` and the handoff handler) or a middleware on those two routes only, on the authorization host only (a client app mounts neither route). A refusal writes no other state and is answered before the service call for the per-IP limits; the per-code and per-lineage checks run where the key is known. Every refusal is `apiresp.WriteError(w, r, apiresp.RateLimited(retryAfter))`.
4. **CORS.** A `429` on handoff or token is still a CORS response for a registered client origin (the client SPA must be able to read it); verify through the host's CORS middleware.
5. **Config surface.** Add the new variables to `.env.example` with their defaults and one-line purpose, and to the config loader's tests. README's configuration table and the prose docs are the docs task's job; list the final names and defaults in this task's status for it.
6. **Tests.** Unit: the client-IP resolver (no proxies; trusted proxy with a chain; spoofed leftmost entries ignored; untrusted peer's header ignored; IPv6; malformed header), each limiter (window, reset, capacity bound, failed-only counting for lineages), config parsing. Integration (`api/internal/integration`): over-limit handoff and token calls answer `429 rate_limited` with `Retry-After` and CORS headers for a client origin; a successful refresh does not count toward the lineage limit; a refused handoff by the per-code limit leaves the code's state as the redemption rules define (do not consume through the limiter). Add the cases to `auth_host_security_integration_test.go`'s header table or a new suite with its own header.
7. `api/openapi.yaml`: `429` responses with `Retry-After` on handoff and token.
8. No new scripts or Makefile targets. Commits end with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

- `make build.api`, `make test`, `make lint` pass.
- Integration suites pass on an ephemeral `postgres:16` container (unique name, Docker-assigned port, never 5433; command in the [plan overview](../overview.md#validation-for-every-implementation-task)).
- `grep -n "AUTH_TRUSTED_PROXIES\|AUTH_HANDOFF_RATE_LIMIT\|AUTH_TOKEN_RATE_LIMIT\|AUTH_REFRESH_FAILURE_LIMIT" .env.example api/internal/config/config.go` finds each variable (or the final names reported).
- `grep -rn "RealIP" api` finds no use.
- `git diff --stat` (excluding `plan/`) touches only `api/internal/`, `api/cmd/server/main.go` (wiring), `moduleforge.module.yaml` (only if a constructor gains an argument; then also the facade per AGENTS.md), `.env.example` and `api/openapi.yaml`.

## Metadata

architectural_impact: true

## Assumptions

- Limits are per process (in memory), like the authorize limit; a multi-replica host multiplies them by the replica count. State that in the config comments; a shared store is not in scope.

## References

- [Code survey notes](../notes/code-survey.md#rate-limits-f).
- [Auth host design, Security considerations](../../docs/mf-standards/architecture/auth-host-design.md#security-considerations) — "Handoff and token brute force".

## Checkpoint hints

- After the client-IP resolver and config with unit tests.
- After the limiters and handler wiring with unit tests.
- After the integration cases.

## Status

- **Outcome:** succeeded (2026-12-03).
- **Validation:** `make build.api`, `make test`, `make lint` pass; integration suites (`authz`, `config`, `integration`) pass on an ephemeral `postgres:16` container (unique name, Docker-assigned port); the variable grep finds every name; `grep -rn RealIP api` finds only the pre-existing warning comment in `api/internal/server/server.go`, no use; the diff outside `plan/` touches only `api/internal/`, `.env.example` and `api/openapi.yaml` (no constructor changed, so no `main.go`, manifest or facade change).
- **Final configuration names and defaults** (for the docs task; all per minute, per process):
  - `AUTH_HANDOFF_RATE_LIMIT` = 60 (handoff calls per client IP, every call counted)
  - `AUTH_HANDOFF_CODE_RATE_LIMIT` = 5 (handoff calls naming one code; added, the task named no variable for the per-code limit)
  - `AUTH_TOKEN_RATE_LIMIT` = 120 (token calls per client IP, every grant type)
  - `AUTH_REFRESH_FAILURE_LIMIT` = 10 (failed refreshes per lineage)
  - `AUTH_TRUSTED_PROXIES` = empty (comma-separated IPs or CIDRs; malformed entry is a startup error)
- **Behavior for the docs task:** handoff and token count the client-IP limit on every call and answer `429 rate_limited` with `Retry-After` (1 to 60 s) after a malformed-body 400; the per-code limit (keyed by the code's SHA-256, bounded store) counts every call naming a code, answers 429 with no `Retry-After` after the missing-field 400, and comes before the code is read, so the code stays redeemable; the per-lineage limit is checked in `SessionService.Refresh` once the presented token resolves, before any write, counts only refusals (never successes, never unknown tokens, never internal errors), and answers 429 with no `Retry-After`. The registered-client-origin CORS policy exposes `Retry-After`.
- **Affected files:** `api/internal/clientip/clientip.go`, `api/internal/config/config.go`, `api/internal/config/trusted_proxies.go`, `api/internal/service/rate_limit.go` (the generic `windowLimiter`, renamed from `authorize_limit.go`), `api/internal/service/session_service.go`, `api/internal/service/session_flows.go`, `api/internal/service/session_errors.go`, `api/internal/handlers/auth/token.go`, `api/internal/server/client_cors.go`, `api/openapi.yaml`, `.env.example`; tests in `api/internal/clientip/`, `api/internal/config/`, `api/internal/service/`, `api/internal/handlers/auth/rate_limit_test.go`, `api/internal/server/client_cors_test.go`, and the new suite `api/internal/integration/auth_rate_limit_integration_test.go` (the shared integration stack lifts these limits in `testConfig`).
- **Assumption applied:** limits are per process; the config comments and `.env.example` say so.
