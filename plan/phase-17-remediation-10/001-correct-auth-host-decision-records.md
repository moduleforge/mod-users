# Correct D34, D35 And D36 In The Architecture Doc

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop. It remediates findings V8vm, f0YM and 7Kdc, which record inaccuracies in the host-model decision records (D34, D35 and D36) of `docs/architecture.md`. The change corrects those three decision records so they describe the current model: the baseline `EXECUTE` grant on `PUBLIC`, the routes that admit registered client origins, and the conditions under which an authorization host sets the host cookie.

## Requirements

1. D34 (docs/architecture.md, currently line 347): replace "`EXECUTE` is revoked from `PUBLIC` and granted to each sibling host's application role, so" with "The baseline revokes `EXECUTE` from `PUBLIC` and issues no `GRANT`; a composing host grants it to each sibling host's application role, so". The rest of the sentence stays unchanged.
2. D35 (currently line 348): replace "the registered origins of unarchived client apps are admitted on a short list of host routes that take a bearer token, so" with "the registered origins of unarchived client apps are admitted, without credentials, on `POST /v1/auth/token`, `POST /v1/auth/handoff`, `GET /v1/session` and every `/v1/session/*` route except `POST /v1/session/authorize`, so", and append after the existing sentence: "A registered client origin gets no CORS headers on any other route, even when `CORS_ORIGINS` lists it, and a failed registry lookup serves the request with no CORS headers. See [CORS](./cors.md#client-origins-on-an-authorization-host)."
3. D36 (currently line 349): insert before the closing "See [The host cookie](...)" sentence: "Only an authorization host sets it, on the response of a sign-in that creates a host session (no parent, no impersonator, the host's own audience) when the request is a same-origin JSON call from the host GUI and at least one unarchived client app has a registered origin; an OIDC sign-in receives it at the `POST /v1/auth/handoff` exchange, and a singleton host sets none."
4. Wording describes the current model only (no history or change narration), names no plan path, phase, task or finding id in the doc being edited, and keeps the detail in sessions-and-tokens.md and cors.md rather than duplicating it.

## Validation

1. D34 no longer says or implies the module grants EXECUTE; it agrees with docs/architecture.md:73, docs/consumer-upgrade-notes.md:156 and the baseline comments at model/migrations/sql/0100_baseline.sql:40.
2. D35's route list matches clientOriginRoute in api/internal/server/client_cors.go and the list in docs/cors.md; the no-CORS-headers clauses match client_cors.go's default and lookup-error branches.
3. D36's set conditions match the "When it is set" paragraph of docs/architecture/sessions-and-tokens.md.
4. A case-insensitive grep for deviation|exception|previously|used to|no longer|replaced on the three edited lines returns nothing; grep -nE "plan/|phase-0" docs/architecture.md returns nothing; the cors.md anchor resolves (link-chain check passes).

## References

1. Finding V8vm in this plan's `plan/findings.yaml`: inaccuracy in the D34 host-model decision record (`EXECUTE` grant wording).
2. Finding f0YM in this plan's `plan/findings.yaml`: inaccuracy in the D35 host-model decision record (client-origin admission routes and CORS scope).
3. Finding 7Kdc in this plan's `plan/findings.yaml`: inaccuracy in the D36 host-model decision record (host cookie set conditions).
