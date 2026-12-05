# Sessions and Tokens

## Purpose and scope

This document records how `mod-users` turns a successful authentication into a revocable session, how that session is carried to the API as a short-lived access token, and how each request is re-checked against the database. It covers the `sessions` row as the unit of revocation, assurance (`acr`, `amr`, `auth_time`), per-request liveness and profile availability, login landing and profile switching, per-tab refresh lineages, step-up, the OIDC handoff code, the host cookie, delegated child sessions for client apps of an authorization host, client-credentials tokens, impersonation sessions and the setup-token bootstrap. It is written for developers who integrate with or change the module, and for operators who need to reason about what a revocation, a policy change or a key rotation does to live traffic.

The model is the one accepted in mod-core's [identity model ADR](https://github.com/moduleforge/mod-core/blob/main/docs/architecture/identity-model.md); this document records mod-users' share of it and the choices the implementation made on top. The data model, the authorization engine and the route list live in [architecture.md](../architecture.md) (see [Data model](../architecture.md#data-model), [API layer](../architecture.md#api-layer) and [Authentication flow](../architecture.md#authentication-flow)); key and configuration handling for the token signer is in [jwt-eddsa.md](../jwt-eddsa.md). SSH key credentials, which authenticate without a session, are in [ssh-keys.md](./ssh-keys.md).

## Table of contents

1. [The session is the revocation unit](#the-session-is-the-revocation-unit)
2. [Assurance: acr, amr and auth_time](#assurance-acr-amr-and-auth_time)
3. [The access token](#the-access-token)
4. [Per-request liveness](#per-request-liveness)
5. [Profile availability](#profile-availability)
6. [Login landing and profile switching](#login-landing-and-profile-switching)
7. [Refresh lineages](#refresh-lineages)
8. [Step-up](#step-up)
9. [The OIDC handoff code](#the-oidc-handoff-code)
10. [The host cookie](#the-host-cookie)
11. [Delegated child sessions](#delegated-child-sessions)
12. [Client-credentials tokens](#client-credentials-tokens)
13. [Impersonation sessions](#impersonation-sessions)
14. [Setup-token bootstrap](#setup-token-bootstrap)
15. [Client contract](#client-contract)

## The session is the revocation unit

A sign-in creates one `mod_users.sessions` row for a `user` principal (service accounts never have a session; they authenticate with a non-interactive credential, see [Client-credentials tokens](#client-credentials-tokens)). Everything a caller can do later hangs off that row, so revoking the row revokes all of it at once.

| Column | Meaning |
|---|---|
| `principal_id`, `app_id` | Who signed in, and the app the session was started for (null when none). Neither can change |
| `acr`, `amr`, `auth_time` | The session's assurance, see the next section |
| `created_at`, `last_seen_at`, `expires_at` | The absolute lifetime is `AUTH_SESSION_MAX_AGE` (default 720 hours) from creation |
| `revoked_at`, `revoke_reason` | Set once on revocation. Reasons: `logout`, `admin`, `credential_revoked`, `principal_disabled`, `refresh_reuse`, `impersonation_ended`, `parent_revoked`, `profile_ended`, `expired` |
| `impersonator_session_id`, `impersonated_profile_id`, `impersonator_profile_id`, `impersonation_reason` | Set together for an impersonation child session, null together otherwise (see [Impersonation sessions](#impersonation-sessions)) |
| `parent_session_id` | Set for a delegated child session of a client app, null otherwise; immutable (see [Delegated child sessions](#delegated-child-sessions)) |

The credentials that authenticated the session are its **factors** (`mod_users.session_factors`, one row per credential, whose principal must equal the session's principal). Each tab's refresh tokens live in `mod_users.session_refresh_tokens` (see [Refresh lineages](#refresh-lineages)).

A session ends in one of these ways, each recorded as a revoke reason and as a `revoke` observation on resource `session`:

- the user logs out (`POST /v1/session/logout`) or revokes it from another session (`DELETE /v1/me/sessions/{uuid}`): `logout`;
- an administrator disables the principal: `principal_disabled`;
- a credential that is one of its factors is revoked, or a party's continuous compliance revokes a party-confined credential: `credential_revoked`;
- a spent refresh token is presented again: `refresh_reuse`;
- it is an impersonation session of a profile that then ends: `profile_ended`;
- it is an impersonation session that is ended, or whose administrator session ended: `impersonation_ended`, `parent_revoked`.
- it is a delegated child session (created by `POST /v1/session/authorize` for a client app) whose parent host session is revoked by any of the paths above: `parent_revoked`. Logging out with a delegated child's own token revokes that child only, never its parent or its siblings;
- it is a delegated child session past its `expires_at` whose app is opened again under the same live parent session: `expired`.

Revocation is never cached or delayed: the next request on any access token of the session fails [liveness](#per-request-liveness), whatever the token's own expiry says.

## Assurance: acr, amr and auth_time

Each credential kind has a registry row (`mod_users.credential_kinds`) giving its class (`interactive` or `non_interactive`), its factor class (`knowledge`, `possession` or `federated`), its base assurance (`base_acr`, 1 to 3), whether a service account may hold it, and its `amr` value.

| Kind | Class | Factor | `amr` | Service account may hold |
|---|---|---|---|---|
| `password` | interactive | knowledge | `pwd` | no |
| `email_otp` | interactive | possession | `otp` | no |
| `oidc` | interactive | federated | `fed` | no |
| `anon` (guest device token) | interactive | possession | `anon` | no |
| `ssh_key` | non-interactive | possession | `swk` | yes |
| `api_key` | non-interactive | knowledge | `swk` | yes |

Every seeded kind has a base `acr` of 1. The session's `acr` is derived from its unrevoked factors by `mod_users.session_acr`: the highest effective `acr` of any factor, raised to 2 when factors of two distinct factor classes are present, capped at 3. Level 3 is reserved for phishing-resistant verification, which no seeded kind provides. An `oidc` factor contributes the identity provider's asserted `acr` only when the provider is configured with `trust_acr`; providers defined only by environment variables never are. `amr` lists the factors' `amr` values. `auth_time` is when the user last proved a factor, and step-up resets it.

Assurance is enforced at three places, all re-evaluated per request:

1. **The operation gate.** Each authorization operation can carry a `min_acr` and a `max_auth_age` (the `impersonate` and `credentials` operations carry a ten-minute `max_auth_age`). The engine refuses a request whose session is below `min_acr` or older than `max_auth_age` with the action-required response `409 users.step_up_required`. See [API layer](../architecture.md#api-layer).
2. **The party gate.** A party's authentication policy (`credential_rule`, `min_acr`) decides which of a party's profiles a session can act as and which of its records an outside actor can reach, see [Profile availability](#profile-availability).
3. **Self-service freshness.** Writes to the caller's own credentials and identifiers require `auth_time` within `AUTH_SELF_SERVICE_MAX_AUTH_AGE` (default 10 minutes), authorize on the session's principal being the target rather than on grants, and refuse a stale session with the same `users.step_up_required` action. A user who just signed in passes without friction, so the gate is unconditional.

The request's `acr` and `auth_time` always come from the session row, never from the token's claims, so a step-up or a factor revocation takes effect for tokens already issued.

## The access token

An access token is a **carrier** for a session (claim `sid`) or for a non-interactive credential (claim `cid`); it is never authoritative on its own. It is an EdDSA (Ed25519) JWT with header `alg: EdDSA` and a `kid` when `JWT_SIGNING_KID` is set. HS256 and a configurable algorithm are gone: pinning one asymmetric algorithm lets offline verifiers hold only a public key and removes the algorithm-confusion surface (see [jwt-eddsa.md](../jwt-eddsa.md)).

| Claim | Session token (`sid`) | Client-credentials token (`cid`) |
|---|---|---|
| `iss` | `LOCAL_ISSUER` | same |
| `aud` | the session app's slug, else `AUTH_DEFAULT_AUDIENCE` | `AUTH_DEFAULT_AUDIENCE`, or the requested app slug |
| `sub` | principal uuid (under impersonation, the impersonated holder's) | principal uuid |
| `sid` / `cid` | session uuid | credential uuid |
| `prof` | acting profile uuid | acting profile uuid |
| `acr`, `amr`, `auth_time` | the session's | the kind's `base_acr`, `["swk"]`, issue time |
| `act` | `{"sub": "<administrator principal uuid>"}` only while impersonating | absent |
| `iat`, `exp` | `exp` is the earlier of `iat` plus `AUTH_ACCESS_TOKEN_TTL` and the session's `expires_at` | `iat` plus `AUTH_CLIENT_CREDENTIALS_TTL` |

`AUTH_ACCESS_TOKEN_TTL` defaults to one hour and may not exceed one hour. There are no `email`, `roles`, impersonation-subject or anonymity claims: roles and administrator authority are never carried, they are the profile's grants, resolved on the server per request.

Verification pins `EdDSA`, then checks `iss`, `exp`, the carrier shape (uuid `sub` and `prof`, exactly one of `sid` and `cid`, a non-empty `aud`) and the audience: `aud` must be in `AUTH_ACCEPTED_AUDIENCES`, or, when that is empty, be the default audience or the slug of a registered, non-archived app. A token addressed to an app is therefore refused once the app is archived. A registered client app's audience (an app with a registered client origin) is accepted only on the `/v1/session` routes, whatever `AUTH_ACCEPTED_AUDIENCES` holds, and refused on every other route. A client app (`AUTH_HOST_URL` set) accepts only its own pinned audience. Verification then runs the liveness query.

**Audience tokens** are a separate artefact for offline verifiers (a managed app acting as a relying party, a relay). `auth.IssueAudienceToken` signs `iss`, `sub` (the principal uuid), `aud`, `iat`, `exp` and caller-supplied extra claims, with the JWS header `typ: aud+jwt`. It carries no `sid` or `cid`, may not set any reserved claim, and the module's own authenticator rejects it, so an audience token can never be replayed as a bearer token against this API. The `typ` header is also checked on external OIDC ID tokens, by a separate check that compares against the same `aud+jwt` constant: optional (absent or empty is accepted), but when present it must be `JWT` or `aud+jwt` (case-insensitive), otherwise the token is rejected. The local carrier verifier separately rejects a `typ` equal to `aud+jwt` (case-insensitive). See [OIDC ID token verification](../architecture.md#oidc-id-token-verification).

The signing key is `JWT_SIGNING_KEY` when set. When it is unset, a key is generated on first boot and persisted in the single-row `mod_users.auth_signing_keys` table, so local development needs no configuration; a client app of a remote authorization host (`AUTH_HOST_URL` set) with no `JWT_SIGNING_KEY` holds no signing key, generates none, issues no token and verifies the host's tokens with `JWT_VERIFY_PUBLIC_KEYS`. The OAuth `state` parameter of the OIDC flow is signed with an HMAC key that is `JWT_SECRET` when set and is otherwise derived from the signing key; `JWT_SECRET` signs nothing else. Details and rotation are in [jwt-eddsa.md](../jwt-eddsa.md).

## Per-request liveness

The authentication middleware (`auth.Authenticator`, exposed as the `requireAuth` and `resolveOrAnonymous` manifest middleware) verifies the token offline and then asks the database once per request, through `mod_users.session_liveness` (for `sid` tokens) or `mod_users.credential_liveness` (for `cid` tokens). The single round trip returns the session or credential, the principal, the acting profile and its party, the impersonator, the app, the authoritative `acr`, `amr` and `auth_time`, and a status. Nothing is cached, so revocation has no latency.

The status is `ok`, or one of:

- a revocation status: `session_revoked`, `session_expired`, `parent_session_ended` (the administrator session of an impersonation is gone), `principal_mismatch` (the token's `sub` or `prof` is not the session's), `credential_revoked`, `credential_expired`. The response is `401 users.session_revoked`;
- a profile lock reason, from [Profile availability](#profile-availability). The response is `401 users.profile_unavailable` with the reason in the error details, and the client shows the reason and its remedy.

A delegated child's liveness also reads its parent: a child whose `parent_session_id` session is revoked or expired answers `parent_session_ended`, beside the impersonation clause, so a host logout ends every app session on its next request.

**Why the entry points are `SECURITY DEFINER`.** A client app's database role cannot read `mod_users.sessions`, `session_factors`, `session_refresh_tokens` or `auth_challenges`: a session write is a direct path to minting a session for any principal, so no app is granted one. An app still has to verify a session token on every request, the party gate reads the session tables too, and the credential list reads three secret-bearing tables, so the SQL entry points an app role reaches run as the role that owns `mod_users`: `mod_users.session_liveness`, which also runs the parent clause; `mod_users.owning_party_gate`, which every authorization check calls through the Go `Authorizer` prelude and which every generated `accessible_<slug>_ids_for_actor` reaches through the `mod_users.access_row_permitted` wrapper; and `mod_users.credential_safe_details`, which returns the non-secret per-kind columns of a principal's credentials for `GET /v1/me/credentials` and `GET /v1/principals/{uuid}/credentials`. These three are the only `SECURITY DEFINER` functions; each pins `search_path = pg_catalog, pg_temp`, qualifies every reference, and has `EXECUTE` revoked from `PUBLIC`. `mod_users.access_row_permitted` is `SECURITY INVOKER` and keeps `EXECUTE` for `PUBLIC`, so the role's grant on it is precautionary. What they reveal is bounded: `session_liveness` answers only for a caller that presents a session's 128-bit uuid, `owning_party_gate` answers one boolean, and `credential_safe_details` reveals the ssh public keys, fingerprints, password identifier bindings and api client ids of any principal id it is given, never a secret; the route authorizes the principal before calling it.

**The client-app grants.** A client app's database role (remote host mode) is granted `SELECT` on `mod_users.users`, `user_identifiers`, `credential_kinds`, `credentials`, `cred_oidc`, `party_authn_policies` and `credential_party_authorizations` only (`credential_liveness` reads `credential_kinds` for client-credentials verification), and `EXECUTE` on `mod_users.session_liveness(UUID, UUID, UUID)`, `mod_users.owning_party_gate(BIGINT, BIGINT, BIGINT, BIGINT, BIGINT)`, `mod_users.access_row_permitted(BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BOOLEAN)` and `mod_users.credential_safe_details(BIGINT)`. It never holds `SELECT` on `cred_password`, `cred_ssh_key` or `cred_api_key`, and it needs no access to `mod_users.oidc_config`, `mod_users.oidc_providers`, the client-origin registry (`mod_users.app_client_origins`) or any session table: a client app computes no OIDC boot state from the database, its session-token path reads no `oidc_providers` row, and it decides its audience without `app_client_origins`. A missing grant surfaces as a database permission error (`42501`) on the one call that reads the table or function. The routes that write `mod_users` or read `oidc_providers` (the party authentication-policy, credential authorization and confinement writes, the credential and API-key issue and revoke routes, principal disable and enable, managed-user creation, profile invitation and `PATCH /v1/profiles/{uuid}`) are served by the authorization host and are not mounted on a client app; a client app answers them `404` (`405` where the path also carries a mounted read). A client app mounts only the reads: `GET /v1/principals`, `GET /v1/principals/{uuid}`, `GET /v1/principals/{uuid}/credentials`, and the profile, authentication-policy and credential-authorization reads under `/v1/parties/{party_uuid}`. See [architecture.md](../architecture.md#data-model).

A request whose session is live and whose profile is available then carries an `opctx.AuthContext` (principal, acting profile, session or credential id, `acr`, `auth_time`, impersonator) and an `auth.Identity` on its context. The authorization engine trusts that context and enforces only the operation gate and the owning-party gate, see [API layer](../architecture.md#api-layer). When the session's app is `invite_only`, the authenticator additionally asks the engine for the `login` operation on the app for the acting profile; a refusal is `403 users.app_login_not_granted`, and an unmet `min_acr` or `max_auth_age` on `login` surfaces as `409 users.step_up_required`.

A request with no `Authorization` header at all is `401`, except on a route group that opts in to `resolveOrAnonymous`, where it proceeds as the shared anonymous system actor (see [Authentication flow](../architecture.md#authentication-flow)). A header that is present but invalid, expired or not live is always `401` and is never downgraded to anonymous.

## Profile availability

A principal acts only as a profile, and a profile is usable by a session only if `mod_users.profile_availability(session, profile)` says `available`. The function runs once for the profile list, the landing chain, a switch, a refresh and every request (inside liveness). Otherwise it names the first failing lock reason:

| Lock reason | Meaning |
|---|---|
| `not_held` | The session's principal does not hold the profile |
| `inactive` | The profile is not `active` (invited, suspended or ended) |
| `principal_disabled` | The principal is disabled |
| `confined` | A factor is confined to another party (see below) |
| `credential_not_authorized` | The party's `authorized` rule is not met: no factor is authorized for the party or confined to it |
| `provider_required` | The party's `provider` rule is not met: no factor from the required OIDC provider |
| `acr_too_low` | The session's `acr` is below the party's `min_acr` |
| `credential_revoked` | Credential-only (`credential_profile_availability`): the credential is revoked; reported before any other rule and before `credential_expired` |
| `credential_expired` | Credential-only (`credential_profile_availability`): the credential's `expires_at` has passed |

The rules, in order:

1. **Held and live.** The profile is held by the session's principal (or is the impersonated profile of an impersonation session), is `active`, and the principal is not disabled.
2. **Confinement.** A credential can be confined to one party (`credentials.confined_to_party_id`); it then authenticates only profiles of that party. The check covers every factor of the session: a session that includes a credential confined to party X can act only as profiles of X, so a managed user's party-controlled credential cannot be used to reach any other party.
3. **The party gate** of the profile's party. Personal profiles have no party gate. A party's authentication policy (`mod_users.party_authn_policies`; no row means `any` and `min_acr` 1) has a `credential_rule` of `any`, `authorized` (a factor must be listed in `credential_party_authorizations` for the party or be confined to it) or `provider` (a factor must come from the required OIDC provider), and a `min_acr`. An outside-collaborator or invitation confirmation (`profile_policy_confirmations`) exempts the profile from the `credential_rule` only, never from `min_acr`.
4. **`min_acr` always.** The session's `acr` must be at least the party's `min_acr`.

Compliance is continuous because the function runs on every request: raising a party's `min_acr`, changing its rule, deauthorizing a credential or revoking a factor locks the affected profiles on the holders' next request without touching any token. Revoking a credential also revokes every session that holds it as a factor.

Client-credentials calls use the sibling `mod_users.credential_profile_availability`, which applies the same rules with the single credential as the only factor and its kind's `base_acr`. The SSH resolver uses it for the profile an SSH key acts as (see [ssh-keys.md](./ssh-keys.md#d9-credentials-operation-and-profile-derivation)). Credential liveness is part of that rule, checked first and in the same statement that reads the credential: a revoked credential yields the lock reason `credential_revoked` and an expired one (`expires_at <= now()`) yields `credential_expired`, the same statuses and order `credential_liveness` uses, and neither reaches the profile rules. This matters because a credential can be revoked or expire between SSH key resolution and profile derivation, and the function is the last gate for SSH and client credentials; a dead credential derives no profile, so a fetch or push is refused. An unknown credential stays `not_held`. Consumers treat only `available` as success, so both reasons are refusals everywhere (the SSH resolver's `ErrSSHKeyNotAuthorized`, `users.profile_unavailable` for a client-credentials profile).

The gate that guards **content owned by a party the acting profile is outside of** is a separate check made by the authorization engine, not by availability: see the owning-party gate in [API layer](../architecture.md#api-layer).

## Login landing and profile switching

A sign-in (password, email code, OIDC, guest, registration, bootstrap, and a handoff exchange) returns a **token response**:

```json
{
  "access_token": "<jwt, or null>", "token_type": "Bearer", "expires_in": 3600,
  "refresh_token": "<opaque, per tab, or null>",
  "session": {"uuid": "...", "acr": 1, "amr": ["pwd"], "auth_time": "RFC3339", "impersonating": false},
  "profile": {"uuid": "...", "kind": "personal", "available": true, "lock": null},
  "selection_required": false,
  "profiles": []
}
```

`profiles` lists every non-ended profile of the principal with its `available` flag and, when locked, the `lock` reason and a `remedy` (for example `sign_in_with_provider`). The token acts as the **landing profile**, chosen by this chain, taking the first candidate that is available to the new session (and admitted by the app's `login` gate). A handoff that carries a profile (a delegated child's code from authorize) skips the chain and lands on that profile alone (see [Delegated child sessions](#delegated-child-sessions)); the chain serves every other sign-in, including an OIDC handoff:

1. the profile the client named (`profile_uuid`), if any, and only that one;
2. the default profile of the credential that signed in (`credentials.default_profile_id`);
3. the user's default profile (`users.default_profile_id`);
4. the user's personal profile;
5. the only available profile, if exactly one is.

When the chain yields nothing, `access_token` is null and `selection_required` is true; the client then calls the refresh grant with a chosen `profile_uuid`. The credential-level default is what lets one sign-in method open straight into a business profile while another opens into the personal one: the operator bootstrap's password lands on the administrator profile, an email-code sign-in lands on the personal profile with the administrator profile locked by the operator party's policy.

**Switching profiles** is `POST /v1/session/switch` with a `profile_uuid`. It re-runs availability, writes nothing, mints no refresh token and returns a new access token acting as that profile for the same session. The active profile therefore lives only on the access token, which is what lets several tabs of one browser act as different profiles under one session. An unavailable profile is `401 users.profile_unavailable`; an invite-only app's gate is `403 users.app_login_not_granted`. An impersonation session cannot switch or fork (`403 users.impersonation_not_allowed`): its only profile is the impersonated one.

## Refresh lineages

Each browser tab owns one **refresh lineage**: a chain of opaque, single-use refresh tokens (`mfr_` prefix, only a SHA-256 hash stored) in `mod_users.session_refresh_tokens`, all under the one session. Tokens in a lineage share a `lineage_uuid`. Every use rotates the token:

- `POST /v1/auth/token` with `grant_type: refresh_token`, the token and the `profile_uuid` to act as marks the presented token used, mints its successor in the same lineage, re-runs the profile's availability and returns a new token response. The successor expires `AUTH_SESSION_IDLE_TIMEOUT` (default 168 hours) from now, and never after the session itself.
- **Reuse detection.** Presenting a token that was already used means a copy of it leaked or a client lost a response. The whole session is revoked (`refresh_reuse`, committed before the error returns) and the call answers `401 users.refresh_reuse`. Per-tab lineages are what keep this sound: tabs that shared one rotating token would raise false alarms on every race.
- An unknown or expired token, or a session that is no longer live, is `401 users.session_revoked`. An unavailable profile is `401 users.profile_unavailable` and rolls the rotation back, so the token stays usable and the client can choose another profile.

The profile is not stored on the lineage: each refresh names it. A profile switch does not touch the lineage either.

**Fork.** A new tab has no lineage. It obtains one with `POST /v1/session/fork`, authenticated by a live access token (typically handed over from a sibling tab), which mints a new lineage under the same session and returns a token response acting as the caller's current profile. Revoking the session ends every lineage at once. An impersonation session cannot fork.

## Step-up

Step-up is **adding or re-verifying a factor in the current session**, not a separate token. It recomputes the session's `acr`, sets `auth_time` to now and returns a fresh access token. The HMAC step-up token, the `X-Step-Up-Token` header, `AUTH_REQUIRE_STEP_UP` and the step-up replay cache of the earlier model no longer exist.

A client reaches step-up when a request is refused with the action-required `409 users.step_up_required` (an operation's `min_acr` or `max_auth_age`, a party's `min_acr`, stale self-service `auth_time`). It then runs one of:

- `POST /v1/session/step-up/password` re-verifies a password of the principal;
- `POST /v1/session/step-up/email-code/request` and `.../verify` send and check an emailed code (a `step_up` challenge bound to the session) and add the email credential as a factor;
- `POST /v1/session/step-up/oidc/{provider}/start` returns an authorize URL; the OIDC callback adds the provider credential as a factor and redirects with `#stepped_up=1`. The principal must hold an active `oidc` credential for the provider.

The password and email-code calls answer with a token response (no refresh token). After the OIDC round trip the client takes a new access token with the refresh grant. The client then retries the interrupted request once. A refused step-up is itself `409 users.step_up_required`. An impersonation session cannot step up: its factors belong to the administrator, and it evaluates its rules on the administrator's session.

Email codes (login, verification and step-up) share the challenge limits of `mod_users.auth_challenges`: at most five verification attempts per code (the final claim consumes it and a correct guess that holds an earlier attempt is refused when a concurrent final claim already did), a 60 second cooldown measured from the newest challenge of the same subject in any state, enforced atomically in the database by `mod_users.create_challenge_with_cooldown`, a five minute default lifetime and single use. Password-reset tokens and handoff codes are high-entropy opaque tokens stored as hashes, not attempt-bounded numeric codes.

## The OIDC handoff code

An OIDC sign-in never puts a token, or anything that refreshes one, in a redirect URL, because URLs land in browser history. The flow is:

1. The browser generates a random verifier (43 to 128 characters of `[A-Za-z0-9-._~]`), keeps it, and calls `GET /v1/auth/oidc/{provider}/start?handoff_challenge=<unpadded base64url SHA-256 of the verifier>`. The challenge is carried in the signed `state`, which is also written to the `oidc_state` cookie. A missing or malformed challenge is `400 users.handoff_challenge_invalid`.
2. The provider redirects to `GET /v1/auth/oidc/{provider}/callback`. The module validates the state and cookie, exchanges the code, verifies the ID token and resolves the verified `(issuer, subject)` against active `oidc` credentials. It **never links an identity by email**: an unknown subject whose email matches an existing account is refused with `#error=account_exists_sign_in_and_link`, and the user signs in another way and links the provider from their account.
3. On a sign-in the callback creates the session and a one-time `login_handoff` challenge (60 second lifetime, single use) bound to the challenge from the state, and redirects to the frontend with `#handoff=<code>`. Link and step-up flows redirect with `#linked=1` and `#stepped_up=1`; a refusal redirects with `#error=<code>` (`account_exists_sign_in_and_link`, `no_account`, `authentication_failed` or `missing_email`).
4. The browser posts the code and the verifier to `POST /v1/auth/handoff`. The module hashes the verifier, compares it in constant time and, if it matches, consumes the code and returns the token response. A missing verifier is `400`. A spent, expired or unknown code, and a wrong or malformed verifier, are all `401 users.invalid_credentials`. The code is single use and every refused redemption spends it: a wrong or malformed verifier, a session that is not live, and a profile that is unavailable (`401 users.profile_unavailable`) each consume the code, so each code admits one redemption attempt. A request that names no verifier, and a call a rate limit refuses (see [Delegated child sessions](#delegated-child-sessions)), is refused before the code is read and leaves it usable. An intercepted code is useless without the verifier that never left the originating browser.

The `oidc_state` cookie is an anti-forgery state for the redirect flow, not an authentication cookie, and its `Path` follows `USERS_COOKIE_PATH` (see [cookie-path.md](../cookie-path.md)). The only authentication cookie is [the host cookie](#the-host-cookie), which only authorize and logout read.

## The host cookie

An authorization host sets the host cookie, `mf_host_session`, so single sign-on survives every host tab being closed: the host GUI's authorize page calls `POST /v1/session/authorize` with no bearer, the host resolves the host session from the cookie, and the user confirms the account before a client app receives a code. The rules follow the [auth host design contract](../mf-standards/architecture/auth-host-design.md#host-cookie), and the cookie is a security-review item.

| Attribute | Value |
|---|---|
| Name | `mf_host_session` |
| Value | 256 bits from the CSPRNG as 43 unpadded base64url characters. It is an opaque reference to one host session, never a token. The database keeps only its SHA-256 digest, one per host session (`mod_users.host_session_cookies`), and looks the cookie up by that digest |
| Flags | `HttpOnly`, `Secure`, `SameSite=Strict`, no `Domain` attribute (host-only). Browsers treat `localhost` and `*.localhost` as secure contexts, so `Secure` holds on a local `http` front door too |
| `Path` | Two cookies with one value: `<base>/v1/session/authorize` and `<base>/v1/session/logout`, where `<base>` is `USERS_COOKIE_PATH`, or the request's own prefix before `/v1/` when it is unset (see [cookie-path.md](../cookie-path.md)). No route is mounted beneath either path |
| Lifetime | `Expires` is the host session's `expires_at` and `Max-Age` the seconds left until it, so the cookie never outlives the session |
| Cleared | `Max-Age=0` on both paths with the same attributes, by a host logout that ends the session the cookie resolves |

**When it is set.** Every sign-in that creates a new host session sets it, on the sign-in's own response: password, email code, registration, guest sign-in, the first-run bootstrap, and the OIDC sign-in, whose session is created at the callback and gets its cookie from the `POST /v1/auth/handoff` exchange that hands it to the tab. Each sets a fresh value for its new session, which overwrites the browser's earlier cookie and leaves the earlier session untouched. Refresh, fork, switch and step-up create no host session and set nothing. A sign-in sets the cookie only when its request passes the same request checks the gate applies (below): a same-origin JSON call from the host GUI. Any other sign-in request (a cross-site or same-site call, a foreign or absent `Origin` without `Sec-Fetch-Site`, a non-JSON content type) gets its normal token response with no `Set-Cookie`, so bearer API clients and a client app's cross-origin handoff are unaffected. A session gets the cookie only when it is a host session (no `parent_session_id`, no `impersonator_session_id`, and the host's own audience: no app, or the app named by `AUTH_DEFAULT_AUDIENCE` with no registered client origin), only on an authorization host (`AUTH_HOST_URL` unset; a client app mounts no sign-in route and never issues it), and only while the host serves authorize for client apps, which means some unarchived client app has a registered origin in `mod_users.app_client_origins`. A singleton host, with no registered client origin, and a host whose client apps are all archived set none.

**Who reads it.** Only `POST /v1/session/authorize` and `POST /v1/session/logout`, through their own gate in the session handler; every other route, including the other `/v1/session` routes and every business route, authenticates with a bearer token alone. The gate runs in this order:

1. The request checks, on every authorize request and on every logout request that carries the cookie: `Sec-Fetch-Site` is `same-origin`, or, when that header is absent, `Origin` equals the host's own origin (the origin of `GUI_BASE_URL`, because the host serves its GUI and API from one origin); and the content type is `application/json`. A repeated header, an absent or `null` `Origin`, or any other `Sec-Fetch-Site` value fails. A failure answers `403 forbidden` before any bearer is verified or cookie read, and a refused logout ends nothing. A client SPA's logout is a non-credentialed CORS bearer call that carries no cookie, so the checks do not apply to it.
2. A request with an `Authorization` header authenticates with the bearer alone. A bearer that fails verification (missing or malformed, invalid, expired or wrong-audience token, revoked session, unavailable profile) answers `401 unauthenticated` and never falls back to the cookie.
3. Otherwise exactly one cookie must be present and resolve a live host session (unrevoked and before `expires_at`). Two or more `mf_host_session` cookies, a value of the wrong shape, an unknown digest, or a dead session answer `401 unauthenticated`.

**Authorize by cookie.** The resolved session goes through every check a bearer-authenticated authorize runs (host audience, not delegated, not an impersonation, the client registration, the `login` grant, the per-session rate limit), with the landing chain choosing the acting profile. Without `confirm: true` it answers `200 {confirmation_required: true, account: {email, profile}, client_app: {client_id, name}}` and issues no code; the check runs in a transaction that is rolled back, so it leaves no child session behind. The host GUI asks "Continue as <account> to <app>" and re-posts with `confirm: true`, which runs every check again and answers the `redirect_url` with the code. The confirmation is a user-facing prompt, not an enforced check. The bearer path ignores `confirm`. The cookie never yields a host access token: authorize answers a code for a client app's delegated session only.

**Logout.** A logout with only the cookie ends the session the cookie resolves (with its delegated and impersonation children) and clears the cookie. A logout with a bearer ends the bearer's session and clears the cookie only when the cookie resolves that same session; any other cookie, and its session, are left alone, and two cookies answer `401`. A delegated child's logout (an in-app logout) carries no cookie and clears nothing. Every logout removes the ended session's digest row.

**Hosts on one machine.** The cookie is host-only and every host's `Path` values are the same, so hosts never share it only because each is reached on a hostname of its own. Production hosts have distinct hostnames; a local run gives each host a distinct `*.localhost` name through its front door (for example `mfmanager.localhost`), never a bare `localhost` with a different port, because cookies ignore ports. A host must not share a registrable parent domain with subdomains outside the deployment's control: a sibling subdomain can set a parent-domain `mf_host_session` that the browser sends beside the host's own, which the host refuses (`401`) until the user clears the site's cookies. The `__Host-` prefix is not used, because it requires `Path=/`.

## Delegated child sessions

On an authorization host, a client app (a managed app whose own server runs with `AUTH_HOST_URL` set) has no sign-in of its own. The user signs in once at the host and each app the user opens gets a **delegated child session**: a `sessions` row for the same principal whose `app_id` is the client app and whose `parent_session_id` names the host session it was delegated from. The rules follow the [auth host design contract](../mf-standards/architecture/auth-host-design.md).

**Creation.** `POST /v1/session/authorize` (`client_id`, an S256 `code_challenge`, `state`) finds or creates the one live child of (host session, app), copies the parent's factors (`asserted_acr` included), `acr`, `amr` and `auth_time` (the parent's, not now), runs the app's `login` gate for the acting profile (the profile the caller's token acts as when the app admits it, else the landing chain's choice), and creates a `login_handoff` challenge bound to the `code_challenge` and to that profile (`auth_challenges.profile_id`; 60 second lifetime, single use) on the child. It answers `redirect_url`, built server-side from the app's registered origins in `mod_users.app_client_origins` (the app's only origin, or the one named by `redirect_origin`), carrying `#code=<code>&state=<state>` in the fragment. The authorize request authenticates with the host session's bearer token, or with the [host cookie](#the-host-cookie) behind the request checks and the confirmation step. The client app redeems the code with the verifier it kept at `POST /v1/auth/handoff`, a non-credentialed CORS call, exactly as in [the OIDC handoff](#the-oidc-handoff-code): the redemption checks the verifier in constant time inside the consuming transaction, every refused redemption spends the code (a failed verifier, a parent that is not live, an unavailable profile), so a retry with the right verifier is refused. The token acts as the challenge's profile, the one the child was gated and observed as and the one the cookie path's confirmation names: when that profile is unavailable to the child, or the app's `login` gate does not admit it, the redemption is refused with `users.profile_unavailable` and spends the code, and no other profile is tried. A delegated child's code that carries no profile (no profile was available at authorize) is refused the same way (`not_held`) and spends the code: the landing chain never runs for a delegated child. Only an OIDC sign-in code, which carries no profile and no delegated child, lands by the landing chain. The answer is a token response whose access token carries `aud` = the app's slug and `sid` = the child's uuid, with a refresh token on a lineage under the child.

**Rules.** The schema (`MF101`) and the authorize handler both enforce them:

| Rule | Effect |
|---|---|
| The parent is a host session | Host audience, no `parent_session_id`, no `impersonator_session_id`. A delegated child, an impersonation session, or a client-audience token cannot authorize: `403 users.delegation_not_allowed`. No app can authorize itself into another |
| One live child per (parent, app) | A partial unique index; opening an app again reuses the live child. A child past its `expires_at` is revoked with `expired` and a new one is created while the parent lives |
| Same principal, a client app | The child's principal equals the parent's, and its `app_id` is set and differs from the parent's |
| Child lifetime | `expires_at` is at most the parent's, and equals it at creation: a child lives exactly as long as its parent, with no separate cap. Access tokens still live at most `AUTH_ACCESS_TOKEN_TTL` and refresh lineages `AUTH_SESSION_IDLE_TIMEOUT` |
| Not an impersonation | A child is never an impersonation, and an impersonation session cannot delegate |
| Immutable | `parent_session_id` never changes after insert |
| No direct sign-in | A client app's session exists only through authorize and handoff. A password, email-code, guest or registration sign-in, or any session creation, that names a registered client app is refused `403 forbidden` with detail `users.direct_sign_in_not_allowed`, before any credential is checked |
| Registered origin | An unknown or archived app, an app with no registered origin and an unregistered `redirect_origin` are all `403 users.client_not_registered`, answered identically |
| Rate limit | Each host session may call authorize `AUTH_AUTHORIZE_RATE_LIMIT` times per minute (default 30), every call counting; over it answers `429 rate_limited` with `Retry-After` (see the rate-limit paragraph below) |

**Rate limits.** Every limit is a fixed one-minute window held in the process's memory: the limiters are per-process, so each replica of a host enforces its own windows. Each refusal is `429 rate_limited`; where the window is keyed by a client address, `Retry-After` carries the whole seconds (1 to 60) until it resets, and the registered-client-origin CORS policy exposes that header.

| Route | Limit | Key and counting |
|---|---|---|
| `POST /v1/session/authorize` | `AUTH_AUTHORIZE_RATE_LIMIT` (30) | The host session; every call counts; `Retry-After` |
| `POST /v1/auth/handoff` | `AUTH_HANDOFF_RATE_LIMIT` (60) | The client address; every call counts, a call with a malformed body included (that call answers `400`); `Retry-After` |
| `POST /v1/auth/handoff` | `AUTH_HANDOFF_CODE_RATE_LIMIT` (5) | The code (keyed by its SHA-256, in a bounded store); every call naming a code counts (a call missing a field answers `400` first); no `Retry-After`; refused before the code is read, so the code stays redeemable |
| `POST /v1/auth/token` | `AUTH_TOKEN_RATE_LIMIT` (120) | The client address; every grant type and every call counts, a call with a malformed body included (that call answers `400`); `Retry-After` |
| `POST /v1/auth/token`, refresh grant | `AUTH_REFRESH_FAILURE_LIMIT` (10) | The refresh lineage; counts only failed refreshes of a token that resolves, checked before any write; no `Retry-After` |

A client address is the connection peer. `X-Forwarded-For` is read only when the peer is inside `AUTH_TRUSTED_PROXIES` (comma-separated IPs or CIDR prefixes, empty by default): the client is then the rightmost `X-Forwarded-For` address that is not itself a configured proxy, entries to its left are client-supplied and never read, and an absent or malformed header, or one made up only of proxy addresses, yields the peer. The resolver never rewrites `r.RemoteAddr`. A deployment behind a reverse proxy must set `AUTH_TRUSTED_PROXIES`, or every client shares the proxy's address and one budget. Per-client-IP limits key an IPv6 client by its `/64` prefix, so a client holding a `/64` cannot take a fresh budget by rotating addresses within it; an IPv4 address, and an IPv4-mapped IPv6 address, key on the exact IPv4 address.

**The cascade.** Revoking the parent by any path (logout, `principal_disabled`, `credential_revoked`, `refresh_reuse`, `admin`, expiry) revokes every child with `parent_revoked`, the same pattern as the impersonation children, and liveness also reads the parent on each request, so a child is live only while its parent is. Revoking a credential or disabling the principal ends the host session and so every app session, because the children share the parent's factors. Removing the user's `login` grant on one app fails that app's next request at its per-request invite-only gate (`403 users.app_login_not_granted`) and leaves the others untouched. Logout with a child's own token (an in-app logout) revokes that child only, never its parent or its siblings; signing out everywhere is the host session's logout.

**Refresh, fork, switch and step-up at the host.** Only the host writes session state, so a client app's SPA sends every session call to the host's API (`authHostUrl`) with the child's token: the refresh grant (`POST /v1/auth/token`) rotates the child's lineage with reuse detection unchanged, and fails once the parent is dead; `POST /v1/session/fork` with a child's token starts a new lineage under the same child for a new tab of the app; `POST /v1/session/switch` returns a token acting as another available profile of the child; and the step-up calls add or re-verify a factor on the child's session. Each acts on the session of the token presented, and a client audience is accepted on exactly these routes (and the token and handoff routes) and refused on every business route, so a token meant for one app never works at the host's business API or at another app. The host's CORS policy admits the registered client origins on these routes, without credentials ([cors.md](../cors.md)).

## Client-credentials tokens

Service accounts authenticate with an `api_key` credential (a `client_id` and a once-shown `client_secret`, stored only as a hash). `POST /v1/auth/token` with `grant_type: client_credentials`, the `client_id`, the `client_secret` and optionally a `profile_uuid` and an `app` slug issues an access token with a `cid` claim. There is no session, no refresh token and no `auth_time` to refresh: the token lives `AUTH_CLIENT_CREDENTIALS_TTL` (default 15 minutes), `amr` is `["swk"]` and `acr` is the kind's base level. The acting profile is the requested one, else the credential's default profile, else the principal's personal profile, and must pass `credential_profile_availability`. Bad credentials are `401 users.invalid_credentials`. Per-request liveness for such a token is `credential_liveness`, so revoking the credential stops the token on its next request. Issuing and revoking keys is the `credentials` operation on the service-account principal, see [API layer](../architecture.md#api-layer).

**The client-credentials audience gate.** A token that names an app (`app`) is issued only after the same `login` gate that guards user sign-in runs for the key's profile on that app (`403 users.app_login_not_granted`, or `409 users.step_up_required`), and the per-request invite-only gate runs again on every request a `cid` token makes, so holding an API key never reaches an invite-only app without its `login` grant. A host grants `login` on a managed app to the service principals of the peers that app declares.

## Impersonation sessions

Impersonation is a **separate child session** of the administrator's own session, not a switch of the administrator's profile.

- `POST /v1/impersonations` takes a `profile_uuid` and a `reason`. It needs the `impersonate` operation on the target profile, whose `max_auth_age` is ten minutes (a stale authentication is `409 users.step_up_required`). The child session records the reason, the real administrator (`impersonator_session_id`), the administrator's acting profile (`impersonator_profile_id`), the impersonated profile, and copies the parent's `acr`, `amr` and `auth_time`, so an impersonation never looks more recently authenticated than its administrator.
- The answer is a token response **without a refresh token**; the token's `sub` and `prof` are the impersonated holder and profile and `act.sub` is the administrator's principal uuid. It lives at most `AUTH_IMPERSONATION_TTL` (default 30 minutes).
- `POST /v1/impersonations/current/renew` extends it to now plus the TTL, never beyond `AUTH_IMPERSONATION_MAX` (default 60 minutes) from its start (`409 users.impersonation_limit_reached` when no room is left). A renewal re-checks that the administrator still holds `impersonate` on the profile, from the **parent session** and as the administrator's recorded acting profile; a refusal answers `403` and ends the impersonation, and an ended parent answers `401 users.session_revoked`. The operation's `max_auth_age` is not re-applied (freshness was enforced at start); `min_acr` still binds.
- `DELETE /v1/impersonations/current` ends it (`impersonation_ended`).

The rules that make it safe:

- **The impersonated actor's rules apply to every operation**, except stopping the impersonation. What the session may do is decided by the impersonated profile's authorizations, and every party's authentication policy applies as for that profile, evaluated on the administrator's factors and `acr` (the parent session), because the child has none of its own (`mod_users.session_policy_factors`). The only exemption is the `credential_rule` when the impersonation was started through a platform operator profile, keyed on the recorded acting profile and not on the principal merely holding an operator profile; `min_acr` binds everyone. Confinement is applied to non-operator administrators on the same key.
- **Nesting is impossible by construction.** A database invariant (`MF101`) forbids an impersonation session whose parent is itself an impersonation, so no authorization check has to catch it, and the nested-impersonation audit confusion of the earlier model cannot occur. `POST /v1/impersonations` additionally refuses a caller whose session is already an impersonation, and the profile held by the caller itself, with `403 users.impersonation_not_allowed`.
- **Credential and identification data is off limits.** An impersonating context is refused credential administration, managed-user creation, party policy and credential authorization writes, and ending a profile. A tracked, planned follow-up replaces these narrow refusals with a general **data protection class** mechanism, not yet built: data and fields would be marked `no-write` (readable, never writable), `no-read` (writable, such as appending a support note, but never readable) or `no-access` (neither, for credentials, names, contact details and other identifying information), and the impersonation-context check would run only when a function touches marked data. Until it exists, the refusals listed in [API layer](../architecture.md#api-layer) are the whole of the protection.
- **Revocation cascades.** Revoking or expiring the administrator's session ends the impersonation on its next request (`parent_session_ended`; the child is revoked with `parent_revoked`). Logging out of the API revokes the caller's own session, so a client that holds an impersonation token must not call logout with it and expect the administrator to be signed out: the client restores the administrator session and logs that out, which revokes the administrator session and, with it, the child. The reference GUI does this.
- **The impersonation token is never refreshed and never replayed as the administrator.** There is no refresh token for it. When the impersonation token expires, a client does not exchange a refresh token for a replacement and does not retry the failed request under the administrator's token (that would run the request as the administrator instead of the impersonated profile); it drops the impersonation token, keeps the administrator's own lineage, and restores the administrator's token through that lineage's refresh grant.
- **Audit.** The administrator is the impersonator on every request made inside the session; start, renew and end are observed as `impersonate`, `update` and `revoke` on resource `impersonation`, targeting the impersonated profile.

## Setup-token bootstrap

A fresh deployment has no operator party and an unconfirmed OIDC configuration. At boot the server mints one **setup token** and prints it according to `TOKEN_DISPLAY`. The token is active while the operator party does not exist **or** OIDC is unconfirmed, and it is the credential for both first-run steps:

- `POST /v1/bootstrap`, with the token in `X-Setup-Token` (checked before the body is read), creates in **one transaction** the first user (bring-your-own, with their own person record, personal profile, verified email identifier with its email-code credential, and a password bound to it), the operator party (an organization, or the first user's own natural person), claims it with mod-core's `core_claim_operator_party` (a single race-free winner, replacing the old unlocked `count(*)` first-user check; losing is `409 users.already_bootstrapped`), the administrator's party profile with a wildcard `manage` grant, the operator party's authentication policy (`credential_rule: authorized`) with the bootstrap password authorized for it and set to land on the administrator profile, and a password session. It answers `201` with a token response landing on the administrator profile.
- `POST /v1/oidc-config/confirm` and the provider routes accept the token only while OIDC is unconfirmed. Confirming OIDC while the bootstrap is pending does not clear the token, so the ordering trap of confirming OIDC first is gone.

Whichever step completes last clears the token. From then on OIDC configuration requires an operator administrator session: a session whose acting profile is an operator profile holding a wildcard `manage` grant. `GET /v1/bootstrap/status` reports `bootstrapped` and `oidc_confirmed`. With `TOKEN_DISPLAY=none` no token is shown, so the bootstrap cannot run. The first-user hook that earlier granted `manage` to whichever account registered first is removed.

## Client contract

**Remote sign-in.** A client app has no sign-in route, and the host refuses a direct sign-in that names a client app (`403 forbidden`, detail `users.direct_sign_in_not_allowed`): a client app's session comes only from authorize and handoff. Its SPA reads `GET /v1/auth/host` on the app's own API; `remote` carries `api_base_url`, `authorize_url` and `client_id`, and the SPA keeps the host's origin as `authHostUrl` (`AUTH_HOST_URL`). `signIn()` generates a PKCE verifier and `state`, keeps both in the tab's `sessionStorage`, and navigates to `authorize_url?client_id=&code_challenge=&code_challenge_method=S256&state=`. Two pages carry the flow: the host mounts `AuthorizePage` at `USERS_GUI_ROUTES.authorize`, and every client app mounts `AuthCallbackPage` at `USERS_GUI_ROUTES.authCallback` (`/auth/callback`), which checks `state`, scrubs the fragment, redeems the code at the host and stores the tokens per tab. Refresh, handoff and every `/v1/session` call then go to `authHostUrl` with `credentials: 'omit'`, while business and `/v1/me` calls stay on the app's API. A deployment with no `AUTH_HOST_URL` is its own host: `signIn()` shows `LoginForm` and the whole flow runs against the one server. The host cookie's role is narrow: it lets the host GUI's authorize page and logout reach the host session when the tab holds no token, on the host's own origin; no client app reads or sends it. The client library's details are in [`gui/README.md`](../../gui/README.md#authorize-and-callback-pages).

The API authenticates with `Authorization: Bearer`; the only cookie it reads for authentication is [the host cookie](#the-host-cookie), on authorize and logout alone. A client holds its tokens per tab (memory or `sessionStorage`), never in `localStorage`, and sends token, refresh and session calls with `credentials: 'omit'`. The host's GUI and API are served from one origin, so the host GUI's own calls to its host (its sign-in calls, which set the host cookie, `POST /v1/session/authorize` and `POST /v1/session/logout`) are same-origin first-party requests that send `credentials: 'same-origin'`, because a browser neither stores nor sends a cookie for a request with `credentials: 'omit'`. A new tab obtains a lineage by forking from an access token a sibling tab hands over (never a refresh token), or by signing in. On `401 users.profile_unavailable` it shows the lock reason and remedy; on `401 users.session_revoked` and `401 users.refresh_reuse` it signs out; on `409 users.step_up_required` it runs a step-up and retries once.

The two OIDC authorize-URL start calls, `POST /v1/me/credentials/oidc/{provider}/start` (link) and `POST /v1/session/step-up/oidc/{provider}/start` (step-up), send `credentials: 'include'` so the browser stores the signed `oidc_state` cookie that the redirect callback validates; a browser discards a cross-origin `Set-Cookie` otherwise. Both calls also carry the Bearer token, and the cookie is anti-forgery state rather than authentication. The sign-in start is a plain browser navigation (`GET /v1/auth/oidc/{provider}/start`) and needs no credentials. The client library's handling is in [`gui/README.md`](../../gui/README.md).

## Related documents

- [docs/architecture.md](../architecture.md) — [Data model](../architecture.md#data-model), the [authorization engine](../architecture.md#api-layer) that consumes the request's context, and the [Authentication flow](../architecture.md#authentication-flow) per channel.
- [docs/jwt-eddsa.md](../jwt-eddsa.md) — signing key, rotation, verify-only deployment and the derived OAuth state key.
- [docs/architecture/ssh-keys.md](./ssh-keys.md) — SSH key credentials, which authenticate without a session.
- [docs/mod-users-spec.md](../mod-users-spec.md) — the functional specification and API checklist.
- [`api/openapi.yaml`](../../api/openapi.yaml) — the authoritative route and schema reference.
