Purpose: Troubleshooting checklist when OIDC login is rejected by the IdP (not by mod-users code).
---
# OIDC login verification — troubleshooting

This doc is a step-by-step for when a user clicks a provider button in
`/auth/login`, gets rejected, and the error is coming from the IdP's
sign-in page rather than from go-oidc / our handler. Standard
symptoms: "not a recognized domain", "you can't login with a personal
account", "AADSTS…" codes, Google consent page that won't advance.

The code-side of the OIDC flow is covered by unit tests. Most real
failures are configuration mismatches between the IdP app registration
and our env / DB.

## First action — rotate the secret if it leaked

If a client_secret showed up in any chat transcript, log, or shared
screen, rotate it before anything else. Azure Portal / Google Cloud
Console → the app → create a new secret → paste into `.env` → `make
dev.restart`.

## Microsoft-specific: Endpoint ↔ signInAudience matrix

The issuer URL used at runtime MUST match the Azure manifest's
`signInAudience` field. Portal radio buttons can drift from the
manifest value — check the manifest directly.

| signInAudience                               | Endpoint                         | Accepts                         |
|---                                           |---                               |---                              |
| `AzureADMyOrg`                               | `/{tenant-id}/v2.0`              | One tenant only                 |
| `AzureADMultipleOrgs`                        | `/organizations/v2.0`            | Any Entra ID tenant, no MSA     |
| `AzureADandPersonalMicrosoftAccount`         | `/common/v2.0`                   | Entra ID + personal MSA         |
| `PersonalMicrosoftAccount`                   | `/consumers/v2.0`                | Personal MSA only               |

To pick "Entra ID + personal": Azure → App registration → Authentication →
Supported account types → "Accounts in any organizational directory …
and personal Microsoft accounts" → Save. Then verify the manifest's
`signInAudience` is exactly `AzureADandPersonalMicrosoftAccount`.

## Universal checks

1. **Redirect URI exact match**. Azure / GCP must have the exact URL we
   use: `http://localhost:8080/v1/auth/oidc/<provider>/callback`.
   Protocol, host, port, path — byte-for-byte. Trailing slashes,
   `https` vs `http`, wrong provider slug → generic IdP rejection.

2. **No stale DB override**. The modal's Save writes an
   `oidc_providers` row that overrides env. If an issuer URL there
   conflicts with the Azure setting, you get the symptoms without any
   env evidence.
   ```
   make dev.db-connect
   users=# SELECT id, issuer_url, client_id FROM oidc_providers WHERE id = 'microsoft';
   ```
   Expect zero rows if relying purely on env. Delete with
   `DELETE FROM oidc_providers WHERE id = 'microsoft';` and restart.

3. **Authorize URL inspection**. Click the provider button in the GUI,
   look at the URL in the browser before authenticating. For
   Microsoft it should start with
   `https://login.microsoftonline.com/common/oauth2/v2.0/authorize?…`
   (or `/organizations/`, `/consumers/`, or a specific tenant GUID —
   whichever matches the signInAudience). If it disagrees with env /
   expectations, you've got a stale DB override or the effective
   merged config isn't what you think.

4. **Enterprise application gotchas** (Microsoft). Even with the right
   signInAudience, Enterprise Applications → [your app] → Properties:
   - "Assignment required?" = No (or assign the test user).
   - Visible to users = Yes if you want it discoverable.

5. **Personal MSA admin-consent**. If scopes require admin consent,
   personal accounts can't grant it. Trim scopes to basics
   (`openid email profile`) when testing with MSA.

## Self-signed issuer certificate

**Symptom:** issuer discovery fails with
`x509: certificate signed by unknown authority`.

OIDC issuer discovery and JWKS fetches verify TLS by default. Remedies:

- Trust the issuer's CA. `SSL_CERT_FILE` applies on Linux and BSD only;
  Go's certificate verification on macOS does not honor it.
  - **Linux and BSD:** point `SSL_CERT_FILE` at a PEM bundle that
    includes the issuer CA, or add the CA to the system trust store.
  - **macOS:** add the issuer CA to the macOS keychain (system trust)
    and set it to trust for SSL. Do not rely on `SSL_CERT_FILE`.
- Local development only: build the verifier with
  `WithInsecureSkipTLSVerify()` alongside `WithOIDC`. It disables
  verification for an `https://` issuer and logs a warning.

## Use the Test button (9.18)

The "Test configuration" button in the provider Edit modal exercises
the full round-trip without touching the current session. After Azure
changes, hit Test — the banner on `/oidc-config` tells you directly
whether the id_token verified, and if not, the exact error.

Flow: click Test → a new tab opens → authenticate at the IdP →
redirected back to `/oidc-config` (under `USERS_COOKIE_PATH` when that is set) with
`test_result=ok` plus `test_email`, `test_sub` and `test_issuer`, or `test_result=fail`
plus `test_error` → banner renders the outcome. Your admin session in the original tab is
untouched; no user records are created or modified.

## Refusals raised by mod-users

Sign-in never returns a token in the redirect. A successful sign-in lands on `/auth/oidc/return`
with a one-time `#handoff=<code>` in the URL fragment, which the page exchanges once at
`POST /v1/auth/handoff`; a refused sign-in lands there with `#error=<code>`. The code is bound
to the browser tab that started the sign-in, so a code pasted into another tab does not work.

The resolver never links an identity by email. The codes below come from the decision table in
`api/internal/auth/resolver.go`:

| Code | Cause | What to do |
|---|---|---|
| `account_exists_sign_in_and_link` | The provider's verified email matches an existing account, and the provider identity is not yet linked | Sign in with the existing method, then link the provider from the signed-in account |
| `no_account` | No linked identity and the provider's `jit_mode` is `none` | Create the account first, or set `jit_mode` to `byo` or `managed` |
| `missing_email` | `jit_mode` is `byo` and the provider returned no email | Request the `email` scope (`openid email profile`) and check the provider returns an email claim |
| `authentication_failed` | The identity is linked to a different provider | Sign in with the provider it is linked to |

### ID token verification failures

Verify errors name the failed check and never echo token content (header, claims or signature).

| Symptom | Cause | What to do |
|---|---|---|
| Algorithm rejected | The token's `alg` is not in the accepted set: the provider's advertised algorithms, limited to `RS*`, `PS*`, `ES*` and `EdDSA` and to `OIDC_ALLOWED_SIGNING_ALGS` / `WithOIDCSigningAlgs` when set. `none` and `HS*` are never accepted | Check the discovery document's `id_token_signing_alg_values_supported` and the restriction; a provider that advertises nothing usable is treated as `RS256` only |
| `no acceptable signing algorithm` at startup | The provider's algorithms and the operator restriction have nothing in common | Widen the restriction or fix the provider's advertised algorithms |
| `unsupported token typ` | The `typ` header is present and non-empty (an empty `typ` is treated as absent) and is not `JWT` or `aud+jwt` (case-insensitive), is not a string, or the token is not in compact form | Have the provider emit `JWT` or omit `typ` |
| Key type mismatch | The token's `kid` resolves to a JWKS key whose type does not fit the algorithm (for example an `EdDSA` token against an RSA key) | Check the provider's JWKS publishes the key matching the `alg` and `kid` |
| `oauth: nonce mismatch` | The ID token has no `nonce` claim, or a different one, than the login request sent | For an authorization-code OIDC provider, the provider must echo the `nonce`; this is fixed on the provider side, not by widening algorithms |

### Just-in-time modes

Each provider row (`oidc_providers`) carries a `jit_mode` that decides what a first sign-in
creates:

| `jit_mode` | First sign-in with no linked account |
|---|---|
| `none` | Refused (`no_account`); no account is created |
| `byo` | Creates a bring-your-own user with its own personal profile |
| `managed` | Creates a user managed by the provider's party; requires `party_id` |

The provider row also carries `party_id` (the party the provider is bound to) and a `trust_acr`
flag. See [docs/architecture.md](./architecture.md) for the provider columns.

### Setup token

The OIDC setup routes accept the setup token only while OIDC is unconfirmed. The token is
cleared when both the bootstrap and the OIDC confirmation are done. If the token was not shown
(`TOKEN_DISPLAY=none`), the bootstrap cannot run until a display mode is configured. For
`localhost`, read it from `GET /v1/oidc-config/setup-token` over loopback. See
[docs/architecture/sessions-and-tokens.md](./architecture/sessions-and-tokens.md#setup-token-bootstrap).

## When code really is the problem

If Test returns a verified token with the right email/sub but real
login still fails, the bug is on our side: UserResolver, multi-tenant
issuer validator, claim mapper, or JWT issuance. Run
`go test ./internal/auth/…` and inspect the Test result payload for
clues.
