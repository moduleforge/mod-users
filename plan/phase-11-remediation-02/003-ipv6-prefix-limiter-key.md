# Key Per-Client-IP Limits on the IPv6 /64 Prefix

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task remediates the findings `sMm6`, `gXCm`, `ZEDe` and `aakW` recorded in this plan's plan/findings.yaml. The per-client-IP limits on `POST /v1/auth/handoff` and `POST /v1/auth/token` key on the exact client address, so a client holding an IPv6 /64 (the usual end-site allocation) can rotate addresses for a fresh budget each time. This task keys those two per-client-IP limiters on the /64 prefix for IPv6 clients while `Resolve` keeps returning the exact address. The per-code and per-lineage limits are unchanged.

The auth host design contract's "Client IP" bullet is amended upstream in docs/mf-standards, a submodule this task does not edit.

This task is security-relevant; security review is required.

The work targets the plan branch plan/auth-host-hardening-decisions and lands through the ordinary per-task loop (implement, validate, review, commit on that branch).

## Requirements

1. A `clientip` limiter-key helper (for example `LimitKey`, or a `Resolver` method) maps an IPv6 client address to its /64 prefix string (`netip.PrefixFrom(addr, 64).Masked()`). An IPv4 address, including an IPv4-mapped one after `Unmap`, stays the exact address, and a non-IP `RemoteAddr` keeps its current pass-through.
2. `Resolve` keeps returning the exact client address. Only the per-client-IP limiter keys (`AllowHandoff` and `AllowToken` via `SessionService.clientIP` in `api/internal/service/rate_limit.go`) use the /64 key. The per-code and per-lineage limits are unchanged.
3. The `clientip` package doc and the `rate_limit.go` comments describe the /64 keying. Do not edit `docs/mf-standards` (submodule); the contract amendment is upstream work.
4. Files likely touched: `api/internal/clientip/clientip.go`, `api/internal/clientip/clientip_test.go`, `api/internal/service/rate_limit.go`, `api/internal/service/rate_limit_test.go`.

## Validation

1. `clientip` tests: two addresses in one /64 give the same key; addresses in different /64s give different keys; IPv4 and IPv4-mapped addresses give the exact IPv4 address; `X-Forwarded-For` resolution feeds the same keying.
2. A service or handler test shows that two IPv6 addresses in one /64 share one `AUTH_TOKEN_RATE_LIMIT` (or handoff) budget, and that the second address is refused once the first has exhausted it.
3. `make build.api`, `make test` and `make lint` pass, and the integration suites pass on an ephemeral `postgres:16` container with a unique name and its own port (never :5433).

## Metadata

tier: sonnet-med

## References

- Finding `sMm6` in this plan's plan/findings.yaml: per-client-IP limits key on the exact IPv6 address, so a /64 holder gets a fresh budget per address and can churn the bounded limiter store.
- Finding `gXCm` in this plan's plan/findings.yaml: `Resolve` returns the full client address; the recommendation is to key IPv6 clients by their /64 prefix at the limiter call sites, keeping `Resolve` exact.
- Finding `ZEDe` in this plan's plan/findings.yaml: the client-IP limits key on the full IPv6 address, the low-priority companion of `sMm6`.
- Finding `aakW` in this plan's plan/findings.yaml: the per-IP and per-code limiters evict entries under the bounded-store capacity, and optionally IPv6 clients may be keyed on the /64 prefix.

## Status

Outcome: succeeded (2026-12-03). `clientip.LimitKey` (and `Resolver.LimitKey`) key IPv6 clients on the /64 prefix; `AllowHandoff` and `AllowToken` apply it; `Resolve` stays exact. Validation: clientip and service tests added; `make build.api`, `make test`, `make lint` passed; integration suites passed on an ephemeral postgres:16 container.

Files: api/internal/clientip/clientip.go, api/internal/clientip/clientip_test.go, api/internal/service/rate_limit.go, api/internal/service/rate_limit_test.go.
