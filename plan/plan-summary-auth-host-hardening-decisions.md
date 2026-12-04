# Plan Summary: auth-host-hardening-decisions

## What was planned and why

This is a federated follow-on plan, auth-host-hardening-decisions, spanning docs-mf-standards, mod-core, mod-users, app-mfmanager and app-mftodo, in that dependency order. It implements user decisions on open items left by the completed managed-login-auth-host plan (mod-users as first-party authorization host; client apps in remote host mode via AUTH_HOST_URL). The decided changes: (a) in remote host mode, mod_users-writing business routes (principal disable/credentials, party profiles/managed-users/authn-policy/credential-authorizations/confinements, profile PATCH) are unmounted (404) in mod-users; (b) a delegated child session acts as the host token's profile (nullable profile column on the login_handoff challenge in the baseline SQL); (c) a failed bearer on POST /v1/session/authorize answers 401 unauthenticated; (d) the host refuses direct sign-in (password, email code, register, OIDC, guest) for registered client-app slugs; (e) a handoff redemption refused for a gate or liveness reason spends the code; (f) core error code rate_limited maps to HTTP 429 (optional Retry-After), returned by the rate-limited authorize/handoff/token routes; (g) doc corrections (CORS allow-list = origins of unarchived apps; remote-mode client apps need no access to oidc_config/oidc_providers and the accurate mod_users SELECT statement; stale app-mftodo 8080 claims in app-mfmanager). Out of scope: party owner login grant actor group, integration-test fail-closed (:5433) work, mod-authz/mod-core/mod-tasks/mod-tags pin bump decisions, authorize-page client-side redirect hardening, published-image.md. Standing rules: test system, no backward compat or data migration; schema only in static baseline files; no new scripts/Makefile targets; never touch Postgres on :5433; never hand-edit pin SHAs (use the repo's own pin/submodule update targets); durable docs describe the current model only (banned-phrase grep: deviat|exception|previously|used to|no longer|replaces|instead of the old|formerly), no plan/finding/phase citations in durable docs; commits end with a blank line then 'Co-Authored-By: Claude Sonnet 5.5 <noreply@anthropic.com>'.

This project's slice is mod-users, third in dependency order and the largest. Upstream already planned: docs-mf-standards phase 1 (`architecture/auth-host-design.md` states decisions a-g and the `rate_limited` row) and mod-core phases 2-3 (`apiresp.ErrRateLimited` mapped to 429, and `apiresp.RateLimited(retryAfter time.Duration) error`, which sets `Retry-After` in whole seconds rounded up). This slice implements decisions a-f in mod-users code and tests, verifies the client-app grant surface (g), and rewrites mod-users' durable docs to the decided model. app-mfmanager and app-mftodo slices follow and consume this slice's manifest and facade changes.

### Clarified instructions

What must change, per decision (the code survey in [code survey notes](./notes/code-survey.md) gives the file-level detail):

1. **(a) Remote-mode route surface.** With `AUTH_HOST_URL` set, `RegisterPrincipalRoutes`, `RegisterPartyRoutes` and `RegisterProfileRoutes` mount only the read routes. Unmounted (404): `POST /v1/principals/{uuid}/disable`, `POST /v1/principals/{uuid}/enable`, `POST /v1/principals/{uuid}/credentials/api-keys`, `POST /v1/principals/{uuid}/credentials/ssh-keys`, `DELETE /v1/principals/{uuid}/credentials/{credential_uuid}`, `POST /v1/parties/{party_uuid}/profiles`, `POST /v1/parties/{party_uuid}/managed-users`, `PUT /v1/parties/{party_uuid}/authn-policy`, `PUT`/`DELETE /v1/parties/{party_uuid}/credential-authorizations/{credential_uuid}`, `PUT`/`DELETE /v1/parties/{party_uuid}/confinements/{credential_uuid}`, `PATCH /v1/profiles/{uuid}`. Mounted reads: `GET /v1/principals`, `GET /v1/principals/{uuid}`, `GET /v1/principals/{uuid}/credentials`, `GET /v1/parties/{party_uuid}/profiles`, `GET /v1/parties/{party_uuid}/authn-policy`, `GET /v1/parties/{party_uuid}/credential-authorizations`. The gating follows the existing `MeHandler`/`SessionHandler` pattern (a `remote *config.RemoteHost` on the handler, set from the manifest's `expr:cfg.Auth.RemoteHost()`). No party-profile `DELETE` route exists today; nothing is added.
2. **(c) Authorize 401.** Every failure to verify a presented bearer on `POST /v1/session/authorize` (missing or malformed header value, invalid or expired token, not-live session, unavailable profile) answers `401` with `error.code` `unauthenticated`, with no cookie fallback. Other routes keep the shared middleware codes.
3. **(b) Child acts as the host token's profile.** The `login_handoff` challenge carries the profile `DelegateInTx` gated and observed the child as (a new nullable column on `mod_users.auth_challenges` in `0100_baseline.sql`, edited in place). `ExchangeHandoff` lands on that profile when it is still available (and admitted by the app gate), else on the landing chain. The cookie-path confirmation names that profile; the host GUI's authorize page shows it beside the account.
4. **(d) No direct sign-in for client apps.** Password login, email-code verify, register and guest sign-in naming an app that has registered client origins (an unarchived app with a row in `mod_users.app_client_origins`) are refused before any credential is verified, consumed or created; no session row and no host cookie result. OIDC sign-in carries no app today: a test pins that its session has the host audience. Client-credentials tokens naming an app are unaffected (peers need them).
5. **(e) Single-use handoff code.** A redemption whose verifier is correct but which is refused for a gate or liveness reason commits the consumption before returning the refusal. Internal errors still roll back.
6. **(f) `rate_limited`.** Authorize's per-session limit answers through `apiresp.RateLimited` with a `Retry-After` hint. The handoff and token routes, which have no rate limit today, gain the limits the auth host design contract requires (see the scope note in [Current status](#current-status)).
7. **(g) Docs.** Verify, with restricted-role integration evidence, which `mod_users` tables a remote-mode client app reads, then rewrite `README.md`, `docs/architecture.md`, `docs/consumer-upgrade-notes.md`, `docs/architecture/sessions-and-tokens.md`, `docs/mod-users-spec.md` and `docs/cors.md` to the decided model.

What must not change: the host's own route surface; the singleton route surface; the session-route and `/v1/me` remote gating already in place; client-credentials minting; the OIDC handoff flow's verifier semantics; error codes on routes other than authorize; any mod-authz, mod-tasks or mod-tags pin.

Success criteria: `make build.api`, `make test`, `make lint` pass; the integration suites (`./internal/authz/...`, `./internal/config/...`, `./internal/integration/...`) pass on an ephemeral `postgres:16` container with a unique name and its own port (never 5433); every decision has a pinning test; durable docs state the current model with no banned phrase and no plan citation. No nested `migrationcontract` test exists in this repo (verified by `find`), so that check is not applicable.

Six phases, numbered 4-9. Security-sensitive tasks are marked; their phase gates warrant a security review.

### Phase 4 — Upstream pins

- `001-bump-mf-standards-and-mod-core-pins` (`haiku-med`, manager-run): bump the `docs/mf-standards` submodule with docs-mf-standards' `propagate-to-consumers.sh --consumers mod-users` (or the equivalent submodule update to `origin/main`), and the `mod-core` pin with `make pins.update REPOS="mod-core"`. No mod-authz, mod-tasks or mod-tags bump.

### Phase 5 — Remote-mode route surface and authorize 401

- `001-unmount-host-write-routes-remote` (`sonnet-high`, security-sensitive): handler `remote` gating, facade and manifest args, dev server and integration harness wiring, registrar tests, parity route-surface assertion, and a restricted-role integration test proving the read routes serve on a client app.
- `002-authorize-bearer-failure-unauthenticated` (`sonnet-med`, security-sensitive): a bearer-failure writer for the authorize gate; unit and integration assertions.

Both tasks are parallel-eligible (disjoint files).

### Phase 6 — Handoff and sign-in hardening

- `001-child-acts-as-host-token-profile` (`sonnet-high`, security-sensitive): baseline column, sqlc, challenge issue and consume, `ExchangeHandoff` preference with fallback, authorize page profile line, tests.
- `002-refuse-direct-sign-in-client-apps` (`opus-med`, security-sensitive, review required): one sign-in app resolver that refuses client apps, used by every direct sign-in entry point, plus a defence-in-depth check at session creation; rework the security matrix to obtain client-audience tokens through authorize and handoff; refusal cases per sign-in method.
- `003-spend-code-on-refused-redemption` (`opus-med`, security-sensitive, review required): commit consumption on every refused redemption; matrix steps.

001 and 002 are parallel-eligible. 003 depends on 001 (both rewrite `ExchangeHandoff`) and runs after it.

### Phase 7 — Rate-limited auth host routes

- `001-authorize-rate-limited-helper` (`sonnet-med`): authorize answers `apiresp.RateLimited(hint)`; the limiter reports the time left in its window.
- `002-handoff-token-rate-limits` (`opus-high`, security-sensitive, review required, scope to confirm): per-client-IP limits on handoff and token, per-code on handoff, per-lineage failed-attempt limit on token, bounded storage, trusted front-door proxy configuration, documented secure defaults, all answering `rate_limited`.

002 runs after 001 (it reuses the limiter shape 001 touches).

### Phase 8 — Client-app grants evidence and durable docs

- `001-verify-client-app-table-reads` (`sonnet-med`): restricted-role integration evidence of the minimal `mod_users` SELECT set for a remote-mode client app; align the test role sets (no `oidc_config`, no `oidc_providers`).
- `002-update-durable-docs` (`sonnet-med`): rewrite README, architecture, consumer upgrade notes, sessions and tokens, spec, CORS and openapi prose to the decided model, using 001's evidence.

002 depends on 001.

### Phase 9 — Documentation updates

- `001-update-architecture-docs` (`sonnet-high`): architecture-conformance review of `docs/architecture.md` and `docs/mod-users-spec.md` against the implemented changes.

## What shipped

### Phase 04 — Upstream Pins

1. **Bump mf-standards Submodule and mod-core Pin** (`001-bump-mf-standards-and-mod-core-pins.md`, tier `haiku-med`) — Submodule docs/mf-standards bumped to docs-mf-standards 32a6aa9; mod-core pin bumped to 9d1393f via make pins.update REPOS=mod-core; build.api and make test pass; make pins.check reports mod-core drift from an unpushed local commit in the sibling checkout (manager action).
   Commit `1a9a8cfb`, merged at `782dc697eb0aa0090eef7416755f71b081c68d4d`.

### Phase 05 — Remote-Mode Route Surface and Authorize 401

1. **Unmount Host-Only Write Routes in Remote Host Mode** (`001-unmount-host-write-routes-remote.md`, tier `sonnet-high`) — Principals, parties and profiles registrars now take the remote host and mount only their reads in remote mode. Facade, manifest, main.go, harness and openapi are updated, and unit, parity and restricted-role integration tests are added. The new restricted-role test exposed that the principal credentials read 500s under the managed-app grant set, and that is recorded as a finding.
   Commit `13a549e6`, merged at `22c5c4296122f4abded6f32b0da237eab2c245cb`.

2. **Authorize Bearer Failure Answers 401 Unauthenticated** (`002-authorize-bearer-failure-unauthenticated.md`, tier `sonnet-med`) — Authorize bearer verification failures (missing or malformed header, invalid, expired or wrong-audience token, not-live session, unavailable profile) now all answer 401 unauthenticated with no details. Logout and other session routes keep the shared codes. The classification lives in api/internal/auth. Unit and integration tests and the OpenAPI text are updated.
   Commit `93f4edbe`, merged at `e3ba787f23fad9a663a36dfb222c7abddc901cfe`.

### Phase 06 — Handoff and Sign-In Hardening

1. **Delegated Child Acts as the Host Token Profile** (`001-child-acts-as-host-token-profile.md`, tier `sonnet-high`) — A delegated code is bound to the profile the child was gated as at authorize. Redemption lands on that profile or is refused with ProfileUnavailable, and the refusal spends the code. OIDC sign-in codes carry no profile and still land by the chain. No landing-chain fallback for handoff codes.
   Commit `08e7539d`, merged at `196f468f60e635a44e2a7212b13d079f792f1a7b`.

2. **Refuse Direct Sign-In for Registered Client Apps** (`002-refuse-direct-sign-in-client-apps.md`, tier `opus-med`) — ResolveSignInApp refuses registered client apps with 403 forbidden / users.direct_sign_in_not_allowed at password, email-code, guest and register sign-in; createSessionRow is a second check. Security-matrix integration tests updated (client-audience tokens via authorize plus handoff) and a DirectSignIn refusal matrix added. Build, make test, make lint and integration suites on ephemeral postgres:16 passed.
   Commit `9487b22f`, merged at `9770ab0a44dda57d9e827b245885adcbb71a4b49`.

3. **Spend the Handoff Code on Every Refused Redemption** (`003-spend-code-on-refused-redemption.md`, tier `opus-med`) — ExchangeHandoff spends the handoff code on every refusal once the code is consumed (wrong verifier, no session, dead session or parent, login gate, unavailable profile, step-up) and rolls back only on internal errors. landHandoff returns gate refusals as refusal. The security matrix re-presents refused codes and checks the code is spent and no refresh token was minted. Build, make test, make lint and integration suites on ephemeral postgres:16 passed. Internal-error rollback is covered by review only (seams allow no test without new production hooks).
   Commit `2af825f4`, merged at `221348171024b43eaeaff8225416047c53f78b98`.

### Phase 07 — Rate-Limited Auth Host Routes

1. **Authorize Rate Limit Through the Core rate_limited Helper** (`001-authorize-rate-limited-helper.md`, tier `sonnet-med`) — The authorize per-session limit now answers through mod-core's RateLimited helper with a producer-clamped Retry-After of 1 to 60 seconds. Limiter and handler tests, the integration assertion and openapi were updated to match.
   Commit `9695fc4a`, merged at `637980b93db87ca1c0e0dc9a30e5009d65bf3363`.

2. **Rate-Limit the Handoff and Token Routes** (`002-handoff-token-rate-limits.md`, tier `opus-high`) — Added a client-IP resolver driven by AUTH_TRUSTED_PROXIES and generalized the authorize limiter into a bounded generic fixed-window limiter. Wired per-IP limits on handoff and token, a hashed per-code limit on handoff, and a failures-only per-lineage limit inside Refresh, all answering 429 rate_limited. Only the own-IP refusal carries Retry-After.
   Commit `44d43376`, merged at `0f719d2c9a5c360c90957f25e186cbf6c5454327`.

### Phase 08 — Client-App Grants Evidence and Durable Docs

1. **Verify the mod_users Tables a Client App Reads** (`001-verify-client-app-table-reads.md`, tier `sonnet-med`) — Re-verified 1b62fe5c against requirements 1-6 and the full validation list on a fresh ephemeral postgres:16; all pass; no new commit; the task-document Status already holds the verified minimal SELECT set and EXECUTE functions.
   Commit `1b62fe5c12f51ec9918e06c3b4978b013cbe737e`, merged at `84deb3399a25114cab08eff5ebc6b3e3584f62c3`.

2. **Update Durable Docs for the Decided Model** (`002-update-durable-docs.md`, tier `sonnet-med`) — Rewrote durable docs (README.md, AGENTS.md, docs/architecture.md, docs/architecture/sessions-and-tokens.md, docs/mod-users-spec.md, docs/consumer-upgrade-notes.md, docs/cors.md) to the decided model in current tense: verified client-app grant set incl. credential_safe_details; unmounted host-only routes 404/405; direct sign-in refusal; authorize 401 and Retry-After; handoff single use on every refused redemption (sessions-and-tokens step 4, Creation paragraph, three spec passages); acting profile; limits and AUTH_TRUSTED_PROXIES; clientip trust rule; /64 IPv6 keying and exact IPv4/IPv4-mapped keying; per-process limiters; stale spec line 423 fixed; AGENTS.md DEFINER and grant statement fixed; UseRefreshToken comment fixed in model/queries/sessions.sql with sqlc regenerated (comment-only diff, no further diff on re-run).
   Commit `5e126a67`, merged at `21e55d4708d9ccd13c69455d2fdce5cec2430752`.

### Phase 09 — Documentation Updates

1. **Update Architecture Docs** (`001-update-architecture-docs.md`, tier `sonnet-high`) — Most of the model was already in the docs. Filled remaining gaps in the architecture doc (API tables, sign-in refusal paragraph, D20 and D25), the spec use cases, and rewrote the CORS Earlier versions section and the Documented exception wording in present tense.
   Commit `0146948e`, merged at `7f9ea949d095410d04f1473afccc9693b04bca62`.

### Phase 10 — Remediation Round 1

1. **Refuse Redemption of a Delegated Handoff Code With No Bound Profile** (`001-fail-closed-profileless-delegated-code.md`, tier `sonnet-high`) — _No digest recorded for **Refuse Redemption of a Delegated Handoff Code With No Bound Profile** — its outcome is in `plan/phase-10-remediation-01/001-fail-closed-profileless-delegated-code.md`._
   Commit `396bf5f2`, merged at `3b31ddb78ec9a625fde9ec3291fb995bce21ca2d`.

2. **End Direct Sessions of an App When It Becomes a Registered Client App** (`002-end-direct-sessions-on-origin-registration.md`, tier `sonnet-high`) — _No digest recorded for **End Direct Sessions of an App When It Becomes a Registered Client App** — its outcome is in `plan/phase-10-remediation-01/002-end-direct-sessions-on-origin-registration.md`._
   Commit `dafe127e`, merged at `93d218c8c88150b89001db648f8f8ad815d69ca5`.

3. **Pin Spend-and-Refuse for the Step-Up Refusal at Handoff Redemption** (`003-pin-step-up-redemption-spend.md`, tier `sonnet-med`) — _No digest recorded for **Pin Spend-and-Refuse for the Step-Up Refusal at Handoff Redemption** — its outcome is in `plan/phase-10-remediation-01/003-pin-step-up-redemption-spend.md`._
   Commit `e9e204c1`, merged at `73a2f94a25a359abec2fe1e38d530a3e17c1035d`.

4. **State the Handoff Single-Use Rule in the OpenAPI Description and Handler Comment** (`004-state-handoff-single-use-rule-api-surface.md`, tier `sonnet-low`) — Stated the general single-use rule and the profile_unavailable refusal in the handoff OpenAPI description and handler comment; validation clean.
   Commit `d5a4b3cd`, merged at `6f9c79fc1c78469a87e437e45c206f3cc668fbc3`.

### Phase 11 — Remediation Round 2

1. **Run Refresh Reuse Detection Before the Lineage Limit** (`001-refresh-reuse-before-lineage-limit.md`, tier `sonnet-high`) — Refresh now treats a spent token as reuse before the lineage limit, reuses the fetched row, and has an accurate doc comment. The lost-race versus expired distinction now comes from the fetched row's ExpiresAt. A new integration test covers an exhausted lineage with both a replayed and an unspent token.
   Commits `8ff11adb`, `160e287e`, merged at `d12611b28b06d08e7b6180221d404302439f4822`.

2. **Make the Trusted Proxy Topology Explicit for Proxied Deployments** (`002-explicit-trusted-proxy-topology.md`, tier `sonnet-med`) — Added a startup slog.Warn for serverless and k8s deployments with an empty AUTH_TRUSTED_PROXIES, with table-driven tests. Added explicit manifest entries with operator comments and updated the .env.example note. Optional requirement 4 (once-per-process warning on untrusted-peer X-Forwarded-For) was not implemented; the task marks it optional.
   Commit `36ead982`, merged at `73dbd84b0acae00b75cf89e71f80ee7b0abc33a9`.

3. **Key Per-Client-IP Limits on the IPv6 /64 Prefix** (`003-ipv6-prefix-limiter-key.md`, tier `sonnet-med`) — Per-client-IP limits now key IPv6 addresses by their /64 prefix in AllowHandoff and AllowToken, via clientip.LimitKey and Resolver.LimitKey. IPv4 and IPv4-mapped addresses stay exact, and the handler call sites are unchanged. Unit and service tests cover same-/64 sharing and cross-/64 isolation, and the integration suites pass on an ephemeral postgres:16.
   Commit `d9b45740`, merged at `62dd62b8fac3a175f73b46a7811af442f448ab76`.

4. **Expose Retry-After on the Static CORS Policy** (`004-static-cors-expose-retry-after.md`, tier `haiku-med`) — The static CORS policy now exposes Retry-After alongside X-Request-ID, with a server test asserting the exposed header on a static-origin request under k8s mode. make build.api, make test, and make lint pass.
   Commit `fcc0b3bf`, merged at `76339f2a9e2a991fe6846f6379dcf5a1d3e0a258`.

## Key decisions

_No `## Why this shape` section is recorded in `plan/overview.md`, so this plan's cross-task rationale was never written down. Per-task outcomes are under "What shipped" above._

## Findings

- **`Zr6Y`** — **Out-of-scope constructor edits in handlers** — dismissed — 2026-12-04 — reason: Stamped ambiguity by default. On reading, it raises no open question.
  Not actionable: phase 5 task 001's own Requirement 3 (Wiring) directs
  updating "any other test constructor call (grep -rn
  "NewPrincipalsHandler\|NewPartiesHandler" api)". So the two one-line
  edits at api/internal/handlers/oidc_config_order_test.go:255 and
  api/internal/integration/order_integration_test.go:78,84 are within
  the task's stated scope. Nothing needs to change and no decision is
  pending.

- **`OlOS`** — **Credentials read 500s under managed grants** — dismissed — 2026-12-04 — reason: Already planned by 8/001 (Verify the mod_users Tables a Client App
  Reads). Requirement 2 of that task runs the whole remote-mode surface,
  including GET /v1/principals/{uuid}/credentials, under app-mfmanager's
  managed-app SELECT set. Its validation says that if a route needs a
  table outside that set, the agent stops and reports rather than
  widening grants. That is exactly this gap. The code confirms the claim:
  model/queries/credentials.sql reads cred_password; the restricted-role
  test grants cred_password, cred_ssh_key and cred_api_key via
  remoteReadExtraTables (api/internal/integration/remote_reads_integration_test.go:42);
  and appRoleTables (definer_liveness_integration_test.go:98) omits them.
  This is pre-existing and not a regression: the credentials read route
  was mounted in every mode before phase 5. It fails closed with a
  generic 500 and exposes no secret. Priority corrected from high to
  medium because it blocks no later work in this plan. How to resolve
  the gap (gate, project, or column-limited grant) is still undecided.
  That decision is carried by the escalation on luh7 rather than a
  second escalation here.

- **`lYZX`** — **Composition roots need signature regen** — dismissed — 2026-12-04 — reason: Not actionable in this repo. The composition roots are in the
  app-mfmanager and app-mftodo repositories, and the plan overview's
  Current status (plan/overview.md, the third precondition bullet) states
  that those slices regenerate their composition roots after this slice
  merges against the new NewPrincipalsHandler(users, remote) and
  NewPartiesHandler(profiles, policy, remote) signatures. No change to
  mod-users resolves it. The dependent work belongs to the downstream
  slices' planned tasks (dispatcher context: app-mfmanager 10/002,
  app-mftodo 14/001; those ids are not in this dispatch's future_tasks).

- **`EWob`** — **Client guidance lists 401 users.session_revo…** — dismissed — 2026-12-04 — reason: Already planned by 8/002 (Update Durable Docs for the Decided Model).
  Its requirements for docs/architecture/sessions-and-tokens.md
  explicitly cover two sections. In "The host cookie" gate order step 2,
  a failed bearer becomes 401 unauthenticated. The "Client contract"
  section is rewritten as well. Those cover the generic 401
  users.profile_unavailable / users.session_revoked guidance at line 298
  that this finding flags.

- **`cYvk`** — **Reviewed, no defect. IsVerificationFailure c…** — dismissed — 2026-12-04 — reason: Not actionable: this is a reviewed-no-defect note, and the code bears
  it out. In api/internal/auth/middleware.go:74-105,
  IsVerificationFailure classifies ErrNoAuthHeader, ErrInvalidToken and
  *NotLiveError. writeAuthorizeBearerError renders those as
  apiresp.ErrUnauthenticated with no details and sends everything else to
  the fail-closed writeAuthError. NewRequireAuthorizeBearerAuth is the
  only user of this writer, so other routes keep their codes. There is no
  defect to fix, and the security concern is moot.

- **`CKe4`** — **Reviewed, no defect. In remote mode only the…** — dismissed — 2026-12-04 — reason: Not actionable: this is a reviewed-no-defect note, and the code bears
  it out. In remote mode (h.remote != nil), RegisterPartyRoutes
  (api/internal/handlers/parties/handler.go:58-75) mounts only the three
  GETs. RegisterProfileRoutes mounts nothing, and RegisterPrincipalRoutes
  (principals/handler.go:51-66) mounts only GET /, GET /{uuid} and GET
  /{uuid}/credentials. The unmounted writes match the non-remote branch
  exactly. The 405-vs-404 difference sits behind authentication and is
  documented in task 001. There is no defect, and the security concern
  is moot. The composition-root note it mentions is item lYZX.

- **`luh7`** — **Defect assessment, not a regression. GET /v1…** — promoted — ref: `luh7` — 2026-12-04

- **`aTMv`** — **Confirm the 403 to 401 change for a redemptio** — dismissed — 2026-12-04 — reason: Not actionable: the question is already settled by the user's decision. A redemption whose host-token profile is unavailable or not admitted by the app gate is refused with ProfileUnavailable, the code is spent, and there is no fallback. A login-gate refusal of a profile-bound code is exactly the "not admitted" case, so 401 users.profile_unavailable (detail app_login_not_granted) is the decided behavior. The upstream contract says the same (docs-mf-standards architecture/auth-host-design.md "login_handoff binding"). The updated tests pin it.

- **`MX8Z`** — **docs/mf-standards/architecture/auth-host-desi** — dismissed — 2026-12-04 — reason: Already planned as 4/001 (bump-mf-standards-and-mod-core-pins). The submodule cannot be edited from this repo. The upstream docs-mf-standards main (commit 1ad1833) already states the binding at architecture/auth-host-design.md line 193: the login_handoff row "carries the profile the host token acts as", and a redemption is refused with no fallback. Task 4/001 bumps docs/mf-standards to upstream main, which brings that text in. In this worktree the submodule is uninitialized, so the stale text the finding quotes comes from the old pin.

- **`hYDB`** — **Docs omit client-app sign-in refusal** — dismissed — 2026-12-04 — reason: Already planned as 8/002 and 9/001. Task 8/002 requires README "Auth host and client apps" to say that direct sign-in naming a client app is refused. It requires the spec's delegated-sessions bullet and sign-in entries to state "the refusal and its code", and sessions-and-tokens "Client contract" to say client-app sessions come only through authorize and handoff. Task 9/001 reviews docs/architecture.md (Authentication flow) and the spec for "the refusal of direct sign-in for client apps". It also confirms that sessions-and-tokens agrees with them.

- **`ZhDQ`** — **WIP commit a4ba8b28 on plan/auth-host-hardeni** — dismissed — 2026-12-04 — reason: Not actionable: the manager has accepted it as-is. The WIP commit a4ba8b28 lacks the trailer, and adding one would need a history rewrite. The final commit 9487b22f carries the correct trailer, and the branch is already merged.

- **`z8ma`** — **Commit trailer on 2af825f4 is the instructed** — dismissed — 2026-12-04 — reason: Not actionable: the manager has accepted it. Commit 2af825f4 carries the Sonnet 5.5 trailer the plan instructs. History is not rewritten, so no change is warranted.

- **`8H4G`** — **ResolveSignInApp calls refuseClientApp (List…** — promoted — ref: `8H4G` — 2026-12-04

- **`yLys`** — **The OIDC handoff section (step 4) still says…** — dismissed — 2026-12-04 — reason: Already planned as 8/002. Its requirements explicitly cover docs/architecture/sessions-and-tokens.md "The OIDC handoff code" and "Delegated child sessions" ("single-use on every refused redemption"). Step 4 of that handoff section is the text this finding flags. Reclassified from conflict to documentation drift.

- **`PQsa`** — **Decision D25 says a wrong or malformed verif…** — dismissed — 2026-12-04 — reason: Already planned as 9/001. That task reviews and updates docs/architecture.md so it reflects "single-use handoff codes" and "the login_handoff challenge's profile column and the child's acting profile", including its decision records. D25's stale verifier-only wording is that work. Task 8/002 also covers architecture decision records "as far as they state ... handoff single use". Reclassified from conflict to documentation drift.

- **`dRuJ`** — **Not reachable from README.md via Markdown li…** — dismissed — 2026-12-04 — reason: Not actionable: api/server/CLAUDE.md is a tool-convention file loaded by directory, not a reader-facing doc. It predates this plan (last touched in commit 17bc64ee), and this phase did not change it. Leaving it unlinked is the intended convention.

- **`rIBq`** — **Links into docs/mf-standards/ (building-appl…** — dismissed — 2026-12-04 — reason: Not actionable: this is environmental. The links target docs/mf-standards, a submodule that is uninitialized in the plan worktree. `make preflight` initializes it, and task 4/001 bumps it. The link targets exist upstream, so no doc change is needed.

- **`3TMR`** — **The new boundary that registered client apps…** — dismissed — 2026-12-04 — reason: Already planned as 8/002 and 9/001. Task 8/002 updates the sessions-and-tokens "Client contract" section (client-app sessions only through authorize and handoff). Its consistency check requires "the refusal code" to read the same in every file that states it. Task 9/001 names "the refusal of direct sign-in for client apps" and confirms that sessions-and-tokens agrees with the architecture and spec docs. The sessions-and-tokens part of hYDB is the same gap. Reclassified from conflict to documentation drift.

- **`EjBx`** — **The auth_challenges row in the data model ta…** — dismissed — 2026-12-04 — reason: Already planned as 9/001. Its files-to-review list names "docs/architecture.md (Data model, including the auth_challenges row ...)" and "the login_handoff challenge's profile column". Reclassified from conflict to documentation drift.

- **`HGhT`** — **DelegateInTx binds the login_handoff challen…** — dismissed — 2026-12-04 — reason: Already fixed by phase-10 task 001 (commit 396bf5f2). landHandoff in
  api/internal/service/session_flows.go (after the profile-bound branch,
  ~line 508) now returns ProfileUnavailable("not_held") as a spend-and-refuse
  refusal when profileID == 0 and sess.ParentSessionID.Valid, so the landing
  chain never runs for a delegated child. Pinned by the integration subtest
  "delegated code with no bound profile: refused as not held, never landed
  by the chain" in TestSecurityMatrix_Codes
  (api/internal/integration/auth_host_security_integration_test.go): it
  suspends the only profile, authorizes (asserting profile_id IS NULL),
  reactivates the profile, and asserts 401 users.profile_unavailable/not_held,
  no tokens, a spent code, and invalid_credentials on retry. The doc claim
  the finding flags is corrected in docs/architecture/sessions-and-tokens.md
  (Creation paragraph: a delegated code with no profile is refused, only an
  OIDC code lands by the chain) and the Handoff handler comment; the
  OpenAPI text no longer claims a delegated code can land by the chain.

- **`2uRH`** — **The grant-removed redemption steps in TestSe…** — dismissed — 2026-12-04 — reason: Already fixed by phase-10 task 003 (commit e9e204c1). TestSecurityMatrix_AccessGate
  gains "redemption refused with step-up required spends the code and mints
  nothing": a profile-bound authorize code, the login operation's
  max_auth_age tightened (setLoginMaxAuthAge) and the child's auth_time aged,
  then redemption asserts 409 users.step_up_required, no tokens,
  wantSpentAndUnminted, and a 401 users.invalid_credentials retry. A unit test
  api/internal/service/session_flows_test.go
  (TestGateRefusal_ClassifiesStepUpAsRefusal) pins that gateRefusal treats a
  wrapped step-up as a refusal and any other error as internal. The
  remaining case the finding names, ErrAppLoginNotGranted on a profile-less
  delegated code, is moot: task 001 refuses every profile-less delegated
  code before the landing chain runs, which is the outcome the finding's own
  recommendation accepts ("otherwise note it is reachable only by an
  app-bound OIDC code, which does not exist").

- **`2LDw`** — **The POST /v1/auth/handoff description states…** — dismissed — 2026-12-04 — reason: Already fixed by phase-10 task 004 (commit d5a4b3cd). The POST
  /v1/auth/handoff description in api/openapi.yaml (~lines 2174-2179) now
  states that every redemption reaching a matching code spends it whatever
  the outcome (wrong verifier, revoked session or parent with
  users.session_revoked, refused profile or app gate, step-up demand,
  success), that only an internal error leaves it usable, and that a request
  with no verifier is refused before the code is read — the sentence the
  finding recommended. The later "a child whose host session is revoked or
  expired is 401 users.session_revoked" sentence is now covered by that
  general rule.

- **`wiuc`** — **DelegateInTx binds the handoff to a profile…** — dismissed — 2026-12-04 — reason: Duplicate of HGhT (same profile-less delegated code issue in
  DelegateInTx/landHandoff), and already fixed by the same change: phase-10
  task 001 (commit 396bf5f2) makes landHandoff refuse a profile-less code on a
  delegated child (sess.ParentSessionID.Valid) with
  ProfileUnavailable("not_held"), discriminating on parent_session_id as this
  finding asks, so neither landing on a later-available profile nor minting a
  selection_required lineage can occur. Pinned by the TestSecurityMatrix_Codes
  subtest "delegated code with no bound profile: refused as not held, never
  landed by the chain" (authorize with every profile unavailable, make one
  available, redemption refused and code spent).

- **`CLqL`** — **The client-app refusal (refuseClientApp, Err…** — dismissed — 2026-12-04 — reason: Already fixed by phase-10 task 002 (commit dafe127e).
  AppClientOriginService.RegisterOriginInTx
  (api/internal/service/client_origins.go, after the savepoint release) now
  runs the new query RevokeDirectSessionsOfApp
  (model/queries/sessions.sql: UPDATE ... WHERE app_id = $1 AND
  parent_session_id IS NULL AND revoked_at IS NULL) in the registration
  transaction with reason admin, the first remedy the finding recommended.
  The revoked session is then refused by Refresh and by the per-request
  liveness check. Pinned by the matrix subtest "registering an origin ends
  the app's live direct sessions": direct login to an origin-less app,
  register an origin, refresh answers 401 users.session_revoked with no
  tokens, and GET /v1/session with the old access token is refused. The
  residual concurrent-login race is tracked separately as zV5e.

- **`BAXe`** — **Spend-on-refusal is asserted for the verifie…** — dismissed — 2026-12-04 — reason: Already fixed by phase-10 task 003 (commit e9e204c1), with the same
  evidence as 2uRH: the TestSecurityMatrix_AccessGate step-up redemption
  subtest asserts the action-required answer, wantSpentAndUnminted and a
  401 users.invalid_credentials retry, and
  TestGateRefusal_ClassifiesStepUpAsRefusal
  (api/internal/service/session_flows_test.go) pins that gateRefusal
  classifies a wrapped step-up error as a refusal and any other error as
  internal, the unit test this finding asked for. The ErrAppLoginNotGranted-on-
  a-profile-less-code step is moot: after task 001 a profile-less delegated
  code is refused before the landing chain, and OIDC sign-in sessions carry
  no app (pinned by the existing "OIDC sign-in carries no app" subtest), so
  the invite-only landing refusal is not reachable through a redemption a
  client app can make. The finding itself notes the internal-error rollback
  cannot be used to un-spend a code without the verifier.

- **`I1Xr`** — **RevokeDirectSessionsOfApp filters on app_id…** — promoted — ref: `I1Xr` — 2026-12-04

- **`qJ8t`** — **Docs omit handoff single-use rule** — promoted — ref: `qJ8t` — 2026-12-04

- **`zV5e`** — **Direct sessions are revoked once at registra…** — promoted — ref: `zV5e` — 2026-12-04

- **`qYm4`** — **The recorded rate-limit row covers only the…** — dismissed — 2026-12-04 — reason: Reclassified from conflict to documentation drift. Already planned: task 08/002
  (phase-08-client-app-grants-and-docs/002-update-durable-docs.md, "Update Durable
  Docs for the Decided Model") rewrites docs/architecture/sessions-and-tokens.md's
  "Rules" rate-limit row and its handoff and token limits, the README trusted-proxy
  variables, and the docs/architecture.md rate-limit statements. It works from
  phase 7 task 002's recorded final names, defaults and behavior.

- **`5j57`** — **When the store is full (attacker-chosen IP/c…** — promoted — ref: `5j57` — 2026-12-04

- **`PYM4`** — **Memory is bounded (4 new limiters plus autho…** — dismissed — 2026-12-04 — reason: Not actionable. The finding concludes "No change required": memory is bounded by
  the fixed capacity (rateLimiterCapacity in api/internal/service/rate_limit.go),
  by design. Its optional tuning ideas have no stated footprint problem to solve.

- **`ANry`** — **Spec says per-IP sign-in throttle absent** — dismissed — 2026-12-04 — reason: Already planned: task 08/002
  (phase-08-client-app-grants-and-docs/002-update-durable-docs.md) explicitly
  rewrites docs/mod-users-spec.md's "Rate limiting and lockout" residual-risk
  bullet (line 423) to "restate what is and is not limited". Its side notes fall
  outside this item's fix. The dangling docs/mf-standards links are checkout state
  (git submodule status shows docs/mf-standards uninitialized, '-' prefix). The
  api/server/CLAUDE.md reachability gap predates this plan and is out of its scope;
  it is raised in flagged_for_manager.

- **`jIhP`** — **The project standard (docs-mf-standards/arch…** — promoted — ref: `jIhP` — 2026-12-04

- **`fjPj`** — **SessionService.Refresh consults refreshLinea…** — fixed — ref: `phase-11-remediation-02/001-refresh-reuse-before-lineage-limit.md` — 2026-12-04

- **`Jg6H`** — **Refresh now calls GetRefreshTokenByHash befo…** — fixed — ref: `phase-11-remediation-02/001-refresh-reuse-before-lineage-limit.md` — 2026-12-04

- **`CHxT`** — **The failures-only lineage limit behaves as d…** — fixed — ref: `phase-11-remediation-02/001-refresh-reuse-before-lineage-limit.md` — 2026-12-04

- **`zAeq`** — **AUTH_TRUSTED_PROXIES defaults to empty, so c…** — fixed — ref: `phase-11-remediation-02/002-explicit-trusted-proxy-topology.md` — 2026-12-04

- **`sMm6`** — **IPv6 per-client-IP rate-limit keying** — fixed — ref: `phase-11-remediation-02/003-ipv6-prefix-limiter-key.md` — 2026-12-04

- **`gXCm`** — **Resolve returns the full client address (add…** — fixed — ref: `phase-11-remediation-02/003-ipv6-prefix-limiter-key.md` — 2026-12-04

- **`ZEDe`** — **Client-IP limits key on the full IPv6 addres…** — fixed — ref: `phase-11-remediation-02/003-ipv6-prefix-limiter-key.md` — 2026-12-04

- **`aakW`** — **The per-IP and per-code limiters evict the e…** — fixed — ref: `phase-11-remediation-02/003-ipv6-prefix-limiter-key.md` — 2026-12-04

- **`Xjsw`** — **Static CORS does not expose Retry-After** — fixed — ref: `phase-11-remediation-02/004-static-cors-expose-retry-after.md` — 2026-12-04

- **`gskd`** — **When UseRefreshToken refuses a row read as u…** — promoted — ref: `gskd` — 2026-12-04

- **`tBi2`** — **AUTH_TRUSTED_PROXIES is shipped as an empty…** — promoted — ref: `tBi2` — 2026-12-04

- **`FtU3`** — **Replaying a spent token is never limited by…** — promoted — ref: `FtU3` — 2026-12-04

- **`z1GF`** — **Lost-race versus expired is now decided in G…** — dismissed — ref: `gskd` — 2026-12-04 — reason: Duplicate of gskd (app-clock vs DB-clock expiry tie-break); tracked once as a promoted followup, narrow edge, no bypass.

- **`DN7h`** — **The shipped k8s configmap sets AUTH_TRUSTED_…** — dismissed — ref: `tBi2` — 2026-12-04 — reason: Reviewer states no change required; manifest value is intentionally explicit plus startup warning, operator-set. Remaining hardening tracked via tBi2.

- **`grrg`** — **Resolve already holds a parsed netip.Addr an…** — dismissed — 2026-12-04 — reason: Constant-cost re-parse per request at current rates; reviewer says not needed. Optimization preference only.

- **`c7d4`** — **LimitKey is correct for the cases reviewed.…** — dismissed — 2026-12-04 — reason: Reviewer confirms LimitKey correct for IPv4, IPv4-mapped, zone, malformed, idempotence; residual notes (/56 rotation, shared /64) are accepted design trade-offs of the decided /64 keying.

- **`V65S`** — **Header comment reflow left one overlong line…** — dismissed — 2026-12-04 — reason: Cosmetic comment wrap preference; no behavior or doc-truth impact.

- **`ZBxp`** — **api/server/CLAUDE.md is a project doc not re…** — promoted — ref: `ZBxp` — 2026-12-04

- **`eJhj`** — **Dangling forward links into docs/mf-standard…** — promoted — ref: `eJhj` — 2026-12-04

- **`BEjL`** — **appRoleTables (the grant set the tests treat…** — promoted — ref: `BEjL` — 2026-12-04

## Remediation

- Rounds used: 2 across all gates (resolved max_rounds: 4 per gate).
- Remediation tasks added: 8 (resolved max_tasks_per_remediation_round per round: 25).
- Remediation phases:
  - `remediation-01` — 4 task(s)
  - `remediation-02` — 4 task(s)
- Security review required: yes (at least one remediation phase carries `security_review: required`).

## Final Task State

# TODO

## Purpose and scope

Tracking document for the active plan.

## Tasks

### Phase 04 — Upstream Pins

- [x] [001-bump-mf-standards-and-mod-core-pins.md](./phase-04-upstream-pins/001-bump-mf-standards-and-mod-core-pins.md) — tier `haiku-med` · branch `plan/auth-host-hardening-decisions-04-001` · commit `1a9a8cfb` · merge `782dc697eb0aa0090eef7416755f71b081c68d4d`

### Phase 05 — Remote-Mode Route Surface and Authorize 401

- [x] [001-unmount-host-write-routes-remote.md](./phase-05-remote-routes-and-authorize-401/001-unmount-host-write-routes-remote.md) — tier `sonnet-high` · branch `plan/auth-host-hardening-decisions-05-001` · commit `13a549e6` · merge `22c5c4296122f4abded6f32b0da237eab2c245cb`
- [x] [002-authorize-bearer-failure-unauthenticated.md](./phase-05-remote-routes-and-authorize-401/002-authorize-bearer-failure-unauthenticated.md) — tier `sonnet-med` · branch `plan/auth-host-hardening-decisions-05-002` · commit `93f4edbe` · merge `e3ba787f23fad9a663a36dfb222c7abddc901cfe`

### Phase 06 — Handoff and Sign-In Hardening

- [x] [001-child-acts-as-host-token-profile.md](./phase-06-handoff-and-sign-in-hardening/001-child-acts-as-host-token-profile.md) — tier `sonnet-high` · branch `plan/auth-host-hardening-decisions-06-001` · commit `08e7539d` · merge `196f468f60e635a44e2a7212b13d079f792f1a7b`
- [x] [002-refuse-direct-sign-in-client-apps.md](./phase-06-handoff-and-sign-in-hardening/002-refuse-direct-sign-in-client-apps.md) — tier `opus-med` · branch `plan/auth-host-hardening-decisions-06-002` · commit `9487b22f` · merge `9770ab0a44dda57d9e827b245885adcbb71a4b49`
- [x] [003-spend-code-on-refused-redemption.md](./phase-06-handoff-and-sign-in-hardening/003-spend-code-on-refused-redemption.md) — tier `opus-med` · branch `plan/auth-host-hardening-decisions-06-003` · commit `2af825f4` · merge `221348171024b43eaeaff8225416047c53f78b98`

### Phase 07 — Rate-Limited Auth Host Routes

- [x] [001-authorize-rate-limited-helper.md](./phase-07-rate-limited-routes/001-authorize-rate-limited-helper.md) — tier `sonnet-med` · branch `plan/auth-host-hardening-decisions-07-001` · commit `9695fc4a` · merge `637980b93db87ca1c0e0dc9a30e5009d65bf3363`
- [x] [002-handoff-token-rate-limits.md](./phase-07-rate-limited-routes/002-handoff-token-rate-limits.md) — tier `opus-high` · branch `plan/auth-host-hardening-decisions-07-002` · commit `44d43376` · merge `0f719d2c9a5c360c90957f25e186cbf6c5454327`

### Phase 08 — Client-App Grants Evidence and Durable Docs

- [x] [001-verify-client-app-table-reads.md](./phase-08-client-app-grants-and-docs/001-verify-client-app-table-reads.md) — tier `sonnet-med` · branch `plan/auth-host-hardening-decisions-08-001` · commit `1b62fe5c12f51ec9918e06c3b4978b013cbe737e` · merge `84deb3399a25114cab08eff5ebc6b3e3584f62c3`
- [x] [002-update-durable-docs.md](./phase-08-client-app-grants-and-docs/002-update-durable-docs.md) — tier `sonnet-med` · branch `plan/auth-host-hardening-decisions-08-002` · commit `5e126a67` · merge `21e55d4708d9ccd13c69455d2fdce5cec2430752`

### Phase 09 — Documentation Updates

- [x] [001-update-architecture-docs.md](./phase-09-doc-updates/001-update-architecture-docs.md) — tier `sonnet-high` · branch `plan/auth-host-hardening-decisions-09-001` · commit `0146948e` · merge `7f9ea949d095410d04f1473afccc9693b04bca62`

### Phase 10 — Remediation Round 1

- [x] [001-fail-closed-profileless-delegated-code.md](./phase-10-remediation-01/001-fail-closed-profileless-delegated-code.md) — tier `sonnet-high` · branch `plan/auth-host-hardening-decisions-10-001` · commit `396bf5f2` · merge `3b31ddb78ec9a625fde9ec3291fb995bce21ca2d`
- [x] [002-end-direct-sessions-on-origin-registration.md](./phase-10-remediation-01/002-end-direct-sessions-on-origin-registration.md) — tier `sonnet-high` · branch `plan/auth-host-hardening-decisions-10-002` · commit `dafe127e` · merge `93d218c8c88150b89001db648f8f8ad815d69ca5`
- [x] [003-pin-step-up-redemption-spend.md](./phase-10-remediation-01/003-pin-step-up-redemption-spend.md) — tier `sonnet-med` · branch `plan/auth-host-hardening-decisions-10-003` · commit `e9e204c1` · merge `73a2f94a25a359abec2fe1e38d530a3e17c1035d`
- [x] [004-state-handoff-single-use-rule-api-surface.md](./phase-10-remediation-01/004-state-handoff-single-use-rule-api-surface.md) — tier `sonnet-low` · branch `plan/auth-host-hardening-decisions-10-004` · commit `d5a4b3cd` · merge `6f9c79fc1c78469a87e437e45c206f3cc668fbc3`

### Phase 11 — Remediation Round 2

- [x] [001-refresh-reuse-before-lineage-limit.md](./phase-11-remediation-02/001-refresh-reuse-before-lineage-limit.md) — tier `sonnet-high` · branch `plan/auth-host-hardening-decisions-11-001` · commit `8ff11adb 160e287e` · merge `d12611b28b06d08e7b6180221d404302439f4822`
- [x] [002-explicit-trusted-proxy-topology.md](./phase-11-remediation-02/002-explicit-trusted-proxy-topology.md) — tier `sonnet-med` · branch `plan/auth-host-hardening-decisions-11-002` · commit `36ead982` · merge `73dbd84b0acae00b75cf89e71f80ee7b0abc33a9`
- [x] [003-ipv6-prefix-limiter-key.md](./phase-11-remediation-02/003-ipv6-prefix-limiter-key.md) — tier `sonnet-med` · branch `plan/auth-host-hardening-decisions-11-003` · commit `d9b45740` · merge `62dd62b8fac3a175f73b46a7811af442f448ab76`
- [x] [004-static-cors-expose-retry-after.md](./phase-11-remediation-02/004-static-cors-expose-retry-after.md) — tier `haiku-med` · branch `plan/auth-host-hardening-decisions-11-004` · commit `fcc0b3bf` · merge `76339f2a9e2a991fe6846f6379dcf5a1d3e0a258`
