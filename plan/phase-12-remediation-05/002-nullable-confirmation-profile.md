# Mark The Authorize Confirmation Profile Nullable In The OpenAPI Contract

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

This task addresses finding `cc17`, recorded in this plan's `plan/findings.yaml`. The Go type `ConfirmationAccount` serializes `Profile *ProfileView` with `json:"profile"`, so the value can be `null` on the wire when no profile is available to act as. The OpenAPI contract for the authorize confirmation response does not declare this, so the published schema disagrees with the served payload.

The work targets the plan branch `plan/managed-login-auth-host` and lands through the ordinary per-task loop (implement, validate, review, and merge into the plan branch like any other task in this plan).

Hint file: `api/openapi.yaml`.

## Requirements

1. In `api/openapi.yaml`, the `AuthorizeConfirmation.account.profile` property stays required but becomes nullable. Express this with the file's existing `allOf` plus `nullable: true` wrapper around the `ProfileView` `$ref`, following the pattern already used elsewhere in that file.
2. The `description` of `AuthorizeConfirmation.account.profile` states that the value is `null` when no profile is available to act as.

## Validation

1. The schema matches the serialized `ConfirmationAccount` (`Profile *ProfileView`, `json:"profile"`), and any OpenAPI lint or validation step run by `make lint` passes.
2. Grep `api/openapi.yaml` and confirm that no other schema used by the authorize response still declares `profile` as non-nullable.

## References

- Finding `cc17` in this plan's `plan/findings.yaml`: the authorize confirmation `account.profile` can serialize as `null`, but the OpenAPI contract declares it non-nullable.

## Status

succeeded, 2026-12-01. `AuthorizeConfirmation.account.profile` in `api/openapi.yaml` is now nullable (allOf + nullable) with a description. `make lint` passed; no other authorize-response schema declares a non-nullable profile.
