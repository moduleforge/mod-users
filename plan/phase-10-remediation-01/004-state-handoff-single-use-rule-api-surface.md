# State the Handoff Single-Use Rule in the OpenAPI Description and Handler Comment

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task remediates the findings `qJ8t` and `2LDw` recorded in this plan's plan/findings.yaml. The API surface for `POST /v1/auth/handoff` does not state the general single-use rule for handoff codes, and it does not say that a delegated code without a usable profile is refused with `users.profile_unavailable`. This task states that rule and that refusal in the OpenAPI description (`api/openapi.yaml`) and in the `Handoff` handler doc comment (`api/internal/handlers/auth/token.go`), in identical terms.

The work targets the plan branch plan/auth-host-hardening-decisions and lands through the ordinary per-task loop (implement, validate, review, commit on that branch). It runs after the profile-less delegated code task, so the text describes the refusal and never claims a delegated redemption can land by the chain. Markdown documentation is out of scope here and is covered by the durable-docs task.

## Requirements

1. The `POST /v1/auth/handoff` description in `api/openapi.yaml` states the general rule: every redemption that reaches a matching code spends it, whatever the outcome. The outcomes are a wrong verifier, a revoked session or parent, a refused profile or app gate, a step-up demand, or success. Only an internal error leaves the code usable. A request with no verifier is refused before the code is read. The description also says that the `session_revoked` answer spends the code.
2. The `Handoff` handler doc comment in `api/internal/handlers/auth/token.go` states the same rule in the same terms.
3. A delegated code that has no usable profile is described as refused with `users.profile_unavailable`. The text never claims that a delegated redemption can land by the chain.
4. Describe the current state only. Written text must carry no plan, phase, task or finding citation. Added lines must not contain the words or fragments: deviat, exception, previously, used to, no longer, replaces, instead of the old, formerly.
5. Files touched: `api/openapi.yaml`, `api/internal/handlers/auth/token.go`.

## Validation

1. `git diff -U0 -- api/openapi.yaml api/internal/handlers/auth/token.go | grep '^+' | grep -nE 'deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly'` prints nothing.
2. The OpenAPI document still validates through the repo's existing lint and test path. `make build.api` and `make lint` pass.

## References

- Finding `qJ8t` in this plan's plan/findings.yaml: the handoff API description does not state the general single-use rule for handoff codes.
- Finding `2LDw` in this plan's plan/findings.yaml: the handoff API surface does not describe the `users.profile_unavailable` refusal for a delegated code without a usable profile.

## Status

succeeded, 2026-12-03. Single-use rule and the profile_unavailable refusal stated in api/openapi.yaml and api/internal/handlers/auth/token.go. Validation: banned-word grep empty; make build.api and make lint pass.
