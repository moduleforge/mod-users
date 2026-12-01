# State The Authorize Exclusion In README Client-Origin CORS Sentences

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses finding peqg of this plan. It states, in the two README client-origin CORS sentences, that registered client origins are allowed on the token, handoff and session routes except `POST /v1/session/authorize`, matching `docs/cors.md`. The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop.

## Metadata

tier: sonnet-low
security_review: not required

## Requirements

1. README.md:62 and the matching clause in README.md:66 say registered client origins are allowed on the token, handoff and session routes except POST /v1/session/authorize, matching docs/cors.md.
2. Current-model wording only, with no plan, phase, task or finding ids.

## Validation

1. Reading README.md:62 and :66 shows the authorize exclusion, consistent with docs/cors.md (Client origins on an authorization host).
2. The project's link-chain check passes.

## References

- Finding peqg: a finding in this plan's `plan/findings.yaml`.

## Status

succeeded, 2026-12-01. README.md client-origin CORS sentences (the CORS paragraph and the Auth host and client apps paragraph) now state the `POST /v1/session/authorize` exclusion, matching docs/cors.md. Link-chain check shows no README breakage (only pre-existing broken links in unrelated plan summaries).
