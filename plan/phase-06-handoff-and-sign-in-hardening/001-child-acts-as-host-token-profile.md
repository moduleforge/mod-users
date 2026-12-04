# Delegated Child Acts as the Host Token Profile

> **Ephemeral plan document.** This file is ephemeral and will be removed after the implementation is complete. Project documents must be updated or created to capture the context and information contained herein. Link only from other plan documents; do not link to this document from non-plan documents.

## Purpose and scope

Make the token a client app redeems at `POST /v1/auth/handoff` act as the profile the delegated child was gated and observed as at authorize (the host token's acting profile when the client app admits it), when that profile is still available at redemption; otherwise the redemption is refused (decided: no landing-chain fallback; the refused redemption spends the code). Today `DelegateInTx` chooses that profile but `ExchangeHandoff` re-runs the landing chain, because the `login_handoff` challenge carries no profile. Spans the static baseline schema, sqlc queries, the challenge service, the delegation and redemption services, and the host GUI's authorize page. **Security-sensitive** (which profile a cross-app token acts as): phase-gate security review.

## Requirements

1. **Schema (static baseline only).** In `model/migrations/sql/0100_baseline.sql`, edit `CREATE TABLE mod_users.auth_challenges` in place: add a nullable `profile_id` referencing the mod-core profile row (match the key column and reference style the baseline already uses for `public.profiles`; choose `ON DELETE SET NULL` or `CASCADE` and justify it in a column comment), and a `CHECK` that it is set only on `kind = 'login_handoff'`. No new migration file and no data migration. If `mod_users.create_challenge_with_cooldown` or any other function inserts into the table with a positional column list, keep it correct.
2. **Queries.** Extend `model/queries/challenges.sql` so the `login_handoff` issue path writes `profile_id` (add a parameter to `CreateChallenge`, or a dedicated query if that keeps the other kinds' call sites unchanged) and the consume path returns it. Regenerate with `cd model && sqlc generate`; commit `model/db/`.
3. **Challenge service.** `IssueTokenInput` gains an optional profile id (0 means none); `ConsumeTokenInTx`'s result exposes it. Only `ChallengeLoginHandoff` may carry one (refuse otherwise, as a programming error).
4. **Delegation.** `DelegateInTx` (`api/internal/service/delegation.go`) issues the challenge with `Delegation.Profile`'s id when it is non-nil. The bearer path stores the host token's profile when admitted; the cookie path stores the landing choice, which is also what the confirmation names, so the confirmed profile and the redeemed profile agree.
5. **Redemption.** `ExchangeHandoff` (`api/internal/service/session_flows.go`): when the challenge carries a profile, land on it if it is available to the child and admitted by the app gate; otherwise REFUSE the redemption with the existing `ProfileUnavailable` refusal. There is no fallback to the landing chain (decided by the user: a fallback could put the child on a profile broader than the one the user confirmed). Task 003 makes every refused redemption spend the code; this task only needs the refusal to be returned and classified as spend-and-refuse so 003 can finish it. The standards doc `architecture/auth-host-design.md` states this model. `landingInput.requestedProfileUUID` (which replaces the chain with no fallback) is the natural fit; verify it returns `ProfileUnavailable` when the requested profile is unavailable or not admitted by the gate, and add that behaviour if it does not. OIDC sign-in codes carry no profile and behave exactly as today (landing chain, since there is no requested profile). The `login` observation stays where it is (written at child creation, as the gated profile).
6. **GUI.** `gui/src/components/authorize-page.tsx`: the confirmation prompt names the account and, when present, the profile the child will act as (for example "Continue as <email> (<profile display name>) to <app>"); keep the email-else-profile fallback for an account with no email. Update `authorize-page.test.tsx`. If the change touches an exported GUI surface, update `gui/README.md` per AGENTS.md.
7. **Tests.**
   - Service or integration: a user acting as a party profile at the host authorizes a client app by bearer; the redeemed token's `prof` is that party profile (not the personal profile the chain would pick). Between authorize and redemption, suspend that profile: redemption is refused (`ProfileUnavailable`), never landing on the chain's profile; assert no token is issued. Also assert redemption is refused when the app's login gate no longer admits the profile. An OIDC sign-in handoff still lands by the chain.
   - Cookie path: the confirmation's `account.profile` equals the redeemed token's profile.
   - Schema: inserting a non-handoff challenge with `profile_id` violates the check (follow `delegation_schema_integration_test.go`'s style).
   - GUI unit test for the prompt text.
8. `api/openapi.yaml`: the handoff and authorize descriptions state which profile the child's token acts as.
9. Commits end with a blank line then `Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>`.

## Validation

- `cd model && sqlc generate` leaves no diff after commit; `make lint` (including `model`'s shadow-db lint of the baseline) passes.
- `make build.api`, `make test` pass; `make build.gui` and the GUI tests pass (build `mod-core/gui` first per AGENTS.md if needed).
- Integration suites pass on an ephemeral `postgres:16` container (unique name, Docker-assigned port, never 5433; command in the [plan overview](../overview.md#validation-for-every-implementation-task)).
- `ls model/migrations/sql/` still lists only `0100_baseline.sql`.
- `git diff --stat` (excluding `plan/`) touches only `model/migrations/sql/0100_baseline.sql`, `model/queries/challenges.sql`, `model/db/`, `api/internal/service/`, `api/internal/handlers/` (only if a handler needs the new field), `api/internal/integration/`, `api/openapi.yaml` and `gui/`.

## Metadata

architectural_impact: true

## Assumptions

- Phase 6 task 003 rewrites the refusal handling of `ExchangeHandoff` after this task; keep the redemption logic readable so that change is local.

## References

- [Code survey notes](../notes/code-survey.md#child-profile-b).
- [Auth host design, Session model](../../docs/mf-standards/architecture/auth-host-design.md#session-model) — the decided `login_handoff` binding (after the phase 4 submodule bump).
- [Sessions and tokens, Login landing](../../docs/architecture/sessions-and-tokens.md#login-landing-and-profile-switching) — the landing chain.

## Checkpoint hints

- After the baseline, queries and regenerated `model/db/`.
- After the service changes and their tests.
- After the GUI change.

## Status

Outcome: succeeded (2026-12-03). `auth_challenges.profile_id` (nullable, FK to `public.profiles` with `ON DELETE CASCADE` so a code never outlives its profile into a landing-chain fallback; CHECK allows it only on `login_handoff`) carries the delegation's profile. `ExchangeHandoff` lands on it via `landHandoff` or refuses with `ProfileUnavailable` (code spent); OIDC codes keep the landing chain. GUI prompt, OpenAPI, and durable docs updated.

Validation: `make lint` (incl. shadow-db), `make build.api`, `make test`, `make build.gui`, GUI tests, integration suites on an ephemeral postgres:16 container, `sqlc generate` no diff, `ls model/migrations/sql/` lists only `0100_baseline.sql`, all green.

Notes: the existing redemption-after-grant-removal tests now expect 401 `users.profile_unavailable` (detail `app_login_not_granted`) instead of 403. Docs touched beyond the listed scope as task-caused drift: `docs/architecture/sessions-and-tokens.md`, `docs/mod-users-spec.md`, `gui/README.md`.
