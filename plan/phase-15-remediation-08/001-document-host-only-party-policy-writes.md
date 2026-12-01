# State That Provider-Bound Party Policy And Credential Confinement Writes Are Host-Only

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses finding 9db1 of this plan. The party-policy routes (`PartiesHandler`, which takes no remote host and is mounted on client apps) read `mod_users.oidc_providers` on paths that a client app's role cannot reach, and the documented client-app grant set does not say so. The task states, in the durable grant docs, that the party authentication-policy writes and the party credential authorization and confinement writes are served by the authorization host only, and that a client app's role fails closed on them with a permission error. No grant, schema, code, or route-mounting change is part of this task.

The work targets plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop.

## Requirements

1. The client-app grant passage in `docs/architecture.md`, specifically the `SECURITY DEFINER` bullet under "Operational requirements for composing hosts", states that the party authentication-policy writes and the party credential authorization and confinement writes are served by the authorization host. On a client app, whose role has no write on `mod_users` and no `SELECT` on `mod_users.oidc_providers`, those writes fail closed with a permission error.
2. The client-app grant paragraph in `docs/architecture/sessions-and-tokens.md` and the Database grants section of `docs/consumer-upgrade-notes.md` carry the same statement, or link to the `docs/architecture.md` passage, and do not contradict it.
3. No grant, schema, code, or route-mounting change is made. Only the documentation passages named in requirements 1 and 2 change.
4. The edited wording describes the current model only: no history phrasing and no plan, phase, task, or finding ids.

## Validation

1. Reading the edited passages in all three documents shows the host-only statement, and the three passages agree with each other.
2. `grep -nE 'deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly'` run on the edited lines returns no new matches.
3. The project's link-chain check passes.

## References

- Finding 9db1 in this plan's `plan/findings.yaml` (type: security, file `api/internal/service/party_policy.go`): the party-policy routes read `mod_users.oidc_providers` through `PutPolicy` (when `required_oidc_provider_id` is set) and through `partyControlled`, and the client-app grant docs do not note these two paths. The finding recommends documenting the provider-bound policy and credential-authorization writes as host-only, with no grant change.

## Status

Outcome: succeeded (2026-12-01). The host-only statement is added to the client-app grant passages in docs/architecture.md, docs/architecture/sessions-and-tokens.md and docs/consumer-upgrade-notes.md; the "reads no oidc_providers row" sentences are scoped to the session-token path so they agree. History-phrase grep on added lines: no matches. Link-chain check: no such target exists in the project; no links were added.
