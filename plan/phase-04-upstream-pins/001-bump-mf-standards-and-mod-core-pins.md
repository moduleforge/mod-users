# Bump mf-standards Submodule and mod-core Pin

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Move mod-users onto the upstream slices of this federated plan: the `docs/mf-standards` submodule pointer (the decided auth host contract and the `rate_limited` reserved code) and the `mod-core` pin in `versions.lock.yaml` (`apiresp.ErrRateLimited` and `apiresp.RateLimited`). **The manager runs this task** after the docs-mf-standards and mod-core slices have merged and been pushed to their `origin/main`: both mechanisms read `origin/main` only, and the submodule propagation script must never run inside a worktree-isolated task session ([submodule propagation, Invocation](../../docs/mf-standards/submodule-propagation.md#invocation)).

## Requirements

1. Confirm both upstream slices are on `origin/main`: `git -C <aggregate>/docs-mf-standards fetch && git -C <aggregate>/docs-mf-standards log origin/main -1`, and the same for `mod-core`. If either is not pushed, stop and report `blocked` naming which.
2. Bump the submodule with the repo-owned mechanism, never by editing a gitlink or SHA by hand: from the docs-mf-standards checkout, `./scripts/propagate-to-consumers.sh --consumers mod-users` (it branches off mod-users' default branch and commits the gitlink), then merge or cherry-pick that commit onto the plan branch. Equivalent and acceptable inside the plan branch's own checkout: `git submodule update --remote docs/mf-standards` followed by `git add docs/mf-standards` (it also reads the submodule's `origin/main`). State which one was used.
3. Bump the mod-core pin: `make pins.update REPOS="mod-core"`. Only the `mod-core` line of `versions.lock.yaml` may change. Do not bump `mod-audit`, `mod-authz`, `mod-tasks` or `mod-tags`.
4. Commit with a message naming both bumps; end the message with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

- `git diff --stat HEAD~1` (excluding `plan/`) shows exactly `docs/mf-standards` and `versions.lock.yaml`.
- `git diff HEAD~1 -- versions.lock.yaml` changes only the `mod-core:` line.
- `git submodule status docs/mf-standards` shows the new commit with no `-`/`+` prefix, and that commit is `origin/main` of docs-mf-standards.
- `grep -n "rate_limited" docs/mf-standards/architecture/api-response-design.md docs/mf-standards/architecture/auth-host-design.md` finds the new rows; `grep -n "func RateLimited" ../mod-core/api/apiresp/*.go` (sibling checkout) finds the helper.
- `make pins.check` reports no drift for `mod-core`.
- `make build.api` and `make test` pass.

## Assumptions

- Local and worktree builds float against the sibling checkouts through `api/go.mod`'s `replace` directives, so phases 5 and 6 do not wait on this task; phase 7 needs the helper present in the sibling `mod-core` checkout.

## References

- [Versions lockfile](../../docs/mf-standards/versions-lockfile.md) — `pins.update` semantics, origin/main as the source of truth.
- [Submodule propagation](../../docs/mf-standards/submodule-propagation.md) — the submodule bump mechanism.
