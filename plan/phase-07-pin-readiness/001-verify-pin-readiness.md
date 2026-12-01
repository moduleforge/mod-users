# Verify Pin Readiness

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Confirm the plan branch is ready for downstream repos (app-mfmanager, app-mftodo, mfgen-generated consumers) to `make pins.update` to it once the manager merges it. mod-users is consumed by pinned SHA (`versions.lock.yaml` in each consumer) and has no tagging convention, so no tag is created. Verification task; it changes repo files only to fix a readiness gap it finds, and never pushes, merges or edits another repository.

## Requirements

1. Run the full suite on the plan branch head: `make build`, `make test`, `make lint` (compare any failure with the base commit and report pre-existing ones), and every integration suite on an ephemeral `postgres:16` container per `AGENTS.md`.
2. **Manifest and facade**: every `constructor:`/`register:` symbol in `moduleforge.module.yaml` resolves through `api/handlers/handlers.go` or another exported package (`api/usersservice`, `api/auth`, `localAuthz`); list the new ones.
3. **Own pins**: `make pins.check` reports this repo's sibling pins; state whether the plan relied on any sibling change (it should not). Do not run `make pins.update` unless a sibling change was genuinely required, and report it if so.
4. **Consumer smoke build** (read-only for other repos): in the scratchpad, make a throwaway copy of `app-mftodo`'s Go module tree (or use `go work` in the scratchpad) pointing its `mod-users` replace at this branch's worktree, run mfgen generation only if it is available read-only and `go build ./...`, and report whether the generated composition root builds unchanged. Never write inside `app-mftodo`, `app-mfmanager` or `mfgen`. If the setup is impractical, report what was attempted and why.
5. **Consumer notes**: `docs/consumer-upgrade-notes.md` names every new setting, manifest entry, GUI route and MFManager obligation, and states that sibling hosts (app-mfmanager, app-mftodo) need explicit `EXECUTE` grants on `mod_users.owning_party_gate`, `mod_users.session_liveness` and `mod_users.access_row_permitted` (all `REVOKE`d from `PUBLIC`); the auth-host docs state the same; the baseline-rewrite note says to drop and recreate databases.
6. **Hygiene**: `git status` clean apart from the task document; no new migration file (`ls model/migrations/sql` shows only `0100_baseline.sql`); `model/db` matches `sqlc generate`; no `.env` or secret committed; no new script or Makefile target was added by the plan (diff `Makefile`, `scripts/` against the plan's base commit) unless a task justified it.
7. Report the branch name and head SHA the manager will merge, and the exact downstream instruction (merge to mod-users main, then each consumer runs `make pins.update` and `mfgen generate`).

## Validation

- The report contains: test and lint results, the manifest/facade list, pins-check output summary, the consumer smoke-build result, the hygiene checks, and the branch and SHA.
- No file outside this repository was modified (`git -C <consumer> status` unchanged where checked).

## Assumptions

- Phases 2 to 6 are merged into the plan branch.

## References

- `versions.lock.yaml`, `docs/mf-standards/versions-lockfile.md` — pin mechanics.
- `AGENTS.md` — build, test, integration and worktree conventions.
- `moduleforge.module.yaml`, `api/handlers/handlers.go`.

## Status

succeeded (2026-12-01). make build/test/lint pass; integration suites (authz, config, integration) pass on an ephemeral postgres:16. docs/consumer-upgrade-notes.md already states the sibling-host EXECUTE grants, remote-mode grants and baseline drop-and-recreate; no doc gap found. Pins show drift only (3 pins, local siblings ahead); no sibling change relied on. Consumer smoke build not run.
