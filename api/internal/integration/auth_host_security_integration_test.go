//go:build integration

package integration

// The security negative matrix of the auth host: every refusal the delegation
// model promises, driven end to end through the real services, handlers,
// authentication middleware, token carrier and the host's CORS middleware.
// Each case names the threat it covers.
//
//	codes (replay, expiry, PKCE, parent revoked, a delegated
//	  code with no profile; a refused
//	  redemption spends the code and mints nothing)         TestSecurityMatrix_Codes
//	delegation sources (child, impersonation, dead host,
//	  client audience)                                      TestSecurityMatrix_DelegationSources
//	direct sign-in naming a client app (password, email
//	  code, register, guest, session creation)              TestSecurityMatrix_DirectSignIn
//	audience confusion                                      TestSecurityMatrix_AudienceConfusion
//	client-credentials gate                                 TestSecurityMatrix_ClientCredentialsGate
//	access gate (child requests, redemption; a refused
//	  redemption spends the code, restoring the grant
//	  does not revive it)                                   TestSecurityMatrix_AccessGate
//	CORS                                                    TestSecurityMatrix_CORS
//	host cookie                                             TestSecurityMatrix_HostCookie
//	cascade and lifetime                                    TestSecurityMatrix_CascadeAndLifetime
//	restricted role                                         TestSecurityMatrix_RestrictedRole
//	open redirect                                           TestSecurityMatrix_OpenRedirect

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	authzdb "github.com/moduleforge/authz-model/db"
	authzsetup "github.com/moduleforge/core-api/authz/setup"
	"github.com/moduleforge/core-api/opctx"
	"github.com/moduleforge/mod-users/api/internal/auth"
	localAuthz "github.com/moduleforge/mod-users/api/internal/authz"
	"github.com/moduleforge/mod-users/api/internal/config"
	"github.com/moduleforge/mod-users/api/internal/server"
	svc "github.com/moduleforge/mod-users/api/internal/service"
)

// wantNoTokens fails when a refusal body carries a token or a redirect.
func (r *resp) wantNoTokens(t *testing.T, what string) {
	t.Helper()
	for _, leak := range []string{"access_token", "refresh_token", "redirect_url"} {
		if strings.Contains(string(r.raw), `"`+leak+`"`) {
			t.Errorf("%s: the refusal carries %s: %s", what, leak, r.raw)
		}
	}
}

// wantSpentAndUnminted fails unless the code's challenge is consumed and its
// session holds no refresh token: a refused redemption commits the consumption
// and nothing else.
func (s *stack) wantSpentAndUnminted(t *testing.T, what, code string) {
	t.Helper()
	if n := s.scanInt64(t, "consumed code", `
SELECT count(*) FROM mod_users.auth_challenges WHERE code_hash = $1 AND consumed_at IS NOT NULL`, svc.HashToken(code)); n != 1 {
		t.Errorf("%s: the code's challenge is not consumed", what)
	}
	if n := s.scanInt64(t, "refresh tokens", `
SELECT count(*) FROM mod_users.session_refresh_tokens r JOIN mod_users.auth_challenges c ON c.session_id = r.session_id
 WHERE c.code_hash = $1`, svc.HashToken(code)); n != 0 {
		t.Errorf("%s: the refused redemption minted %d refresh tokens for the code's session", what, n)
	}
}

// ---------------------------------------------------------------------------
// 1. Codes
// ---------------------------------------------------------------------------

func TestSecurityMatrix_Codes(t *testing.T) {
	c := env.seedClient(t, false)
	host := env.register(t).tk
	code := func(t *testing.T) string {
		t.Helper()
		_, code, _ := env.authorize(t, host.access(), authorizeReq(c.slug, "s")).redirect(t)
		return code
	}
	redeem := func(t *testing.T, body map[string]string) *resp {
		t.Helper()
		return env.do(t, http.MethodPost, "/v1/auth/handoff", "", body)
	}

	t.Run("replayed code: the second redemption is refused", func(t *testing.T) {
		code := code(t)
		redeem(t, handoffBody(code)).wantStatus(t, http.StatusOK)
		r := redeem(t, handoffBody(code))
		r.wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
		r.wantNoTokens(t, "replay")
	})

	t.Run("expired code: refused past its 60 s lifetime", func(t *testing.T) {
		code := code(t)
		env.exec(t, "expire code", `UPDATE mod_users.auth_challenges SET expires_at = now() - interval '1 second' WHERE code_hash = $1`, svc.HashToken(code))
		r := redeem(t, handoffBody(code))
		r.wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
		r.wantNoTokens(t, "expiry")
	})

	t.Run("PKCE mismatch: refused, and it consumes the code", func(t *testing.T) {
		code := code(t)
		r := redeem(t, map[string]string{"code": code, "verifier": strings.Repeat("a", 43)})
		r.wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
		r.wantNoTokens(t, "PKCE mismatch")
		// The code is single-use: a retry with the right verifier is refused too.
		r = redeem(t, handoffBody(code))
		r.wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
		r.wantNoTokens(t, "retry after a PKCE mismatch")
	})

	t.Run("missing verifier: 400", func(t *testing.T) {
		code := code(t)
		r := redeem(t, map[string]string{"code": code}).wantStatus(t, http.StatusBadRequest)
		r.wantNoTokens(t, "missing verifier")
	})

	t.Run("unknown code: refused", func(t *testing.T) {
		redeem(t, handoffBody(strings.Repeat("z", 43))).wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
	})

	t.Run("revoked parent: the code of its child is refused", func(t *testing.T) {
		a := env.register(t)
		h := env.login(t, a)
		_, code, _ := env.authorize(t, h.access(), authorizeReq(c.slug, "s")).redirect(t)
		env.do(t, http.MethodPost, "/v1/session/logout", h.access(), nil).wantStatus(t, http.StatusNoContent)
		r := redeem(t, handoffBody(code))
		if r.status != http.StatusUnauthorized {
			t.Fatalf("redemption after the parent's logout = %d, want 401; body=%s", r.status, r.raw)
		}
		r.wantNoTokens(t, "revoked parent")
		// The refusal spends the code: a retry is refused as a spent code.
		env.wantSpentAndUnminted(t, "revoked parent", code)
		r = redeem(t, handoffBody(code))
		r.wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
		r.wantNoTokens(t, "retry after a revoked parent")
	})

	t.Run("expired parent: the code of its child is refused", func(t *testing.T) {
		a := env.register(t)
		h := env.login(t, a)
		_, code, _ := env.authorize(t, h.access(), authorizeReq(c.slug, "s")).redirect(t)
		env.exec(t, "expire parent", `UPDATE mod_users.sessions SET expires_at = now() - interval '1 second' WHERE uuid = $1::uuid`, h.Session.UUID)
		r := redeem(t, handoffBody(code))
		r.wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
		r.wantNoTokens(t, "expired parent")
	})

	t.Run("delegated code with no bound profile: refused as not held, never landed by the chain", func(t *testing.T) {
		a, cookie := env.registerHost(t)
		personal := env.personalProfileID(t, env.principalID(t, a.Email))
		// No profile is available when the delegation is authorized, so the code
		// is issued with a NULL profile.
		env.exec(t, "suspend personal profile", `UPDATE profiles SET status = 'suspended' WHERE entity_id = $1`, personal)
		_, code, _ := env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "s"), sameOrigin, cookie).redirect(t)
		if n := env.scanInt64(t, "code without a profile", `
SELECT count(*) FROM mod_users.auth_challenges WHERE code_hash = $1 AND profile_id IS NULL`, svc.HashToken(code)); n != 1 {
			t.Fatalf("the delegated code is bound to a profile, want NULL")
		}
		// A profile becomes available before the redemption: the landing chain
		// would land the child on it, a profile the user never confirmed.
		env.exec(t, "reactivate personal profile", `UPDATE profiles SET status = 'active' WHERE entity_id = $1`, personal)
		r := redeem(t, handoffBody(code))
		r.wantError(t, http.StatusUnauthorized, "users.profile_unavailable", "not_held")
		r.wantNoTokens(t, "profile-less delegated code")
		env.wantSpentAndUnminted(t, "profile-less delegated code", code)
		r = redeem(t, handoffBody(code))
		r.wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
		r.wantNoTokens(t, "retry after a profile-less delegated code")
	})
}

// ---------------------------------------------------------------------------
// 2. Delegation sources
// ---------------------------------------------------------------------------

func TestSecurityMatrix_DelegationSources(t *testing.T) {
	c := env.seedClient(t, false)
	other := env.seedClient(t, false)
	a := env.register(t)
	host := env.login(t, a)

	t.Run("delegated child token: refused", func(t *testing.T) {
		child := env.delegate(t, host.access(), c)
		for _, slug := range []string{other.slug, c.slug} {
			r := env.authorize(t, child.access(), authorizeReq(slug, "s"))
			r.wantError(t, http.StatusForbidden, "forbidden", "users.delegation_not_allowed")
			r.wantNoTokens(t, "child source")
		}
	})

	t.Run("impersonation token: refused", func(t *testing.T) {
		party := env.seedParty(t, "Sec Imp "+uniq("p"))
		admin := env.newImpAdmin(t, party)
		m := env.newMember(t, party)
		imp := env.startImp(t, admin.tok.access(), m.profUUID, "support").wantStatus(t, http.StatusCreated).tok(t)
		r := env.authorize(t, imp.access(), authorizeReq(other.slug, "s"))
		r.wantError(t, http.StatusForbidden, "forbidden", "users.delegation_not_allowed")
		r.wantNoTokens(t, "impersonation source")
	})

	t.Run("token whose audience is a client app: refused", func(t *testing.T) {
		// A client-audience session exists only as a delegated child: a direct
		// sign-in naming a client app is refused (TestSecurityMatrix_DirectSignIn).
		clientTok := env.delegate(t, host.access(), c)
		if cl := claimsOf(t, clientTok.access()); !audContains(cl["aud"], c.slug) {
			t.Fatalf("aud = %v, want %s", cl["aud"], c.slug)
		}
		r := env.authorize(t, clientTok.access(), authorizeReq(other.slug, "s"))
		r.wantError(t, http.StatusForbidden, "forbidden", "users.delegation_not_allowed")
		r.wantNoTokens(t, "client audience source")
	})

	t.Run("revoked host session: 401", func(t *testing.T) {
		b := env.login(t, a)
		env.do(t, http.MethodPost, "/v1/session/logout", b.access(), nil).wantStatus(t, http.StatusNoContent)
		r := env.authorize(t, b.access(), authorizeReq(other.slug, "s"))
		r.wantError(t, http.StatusUnauthorized, "unauthenticated", "")
		r.wantNoTokens(t, "revoked host")
	})

	t.Run("expired host session: 401", func(t *testing.T) {
		b := env.login(t, a)
		env.exec(t, "expire host", `UPDATE mod_users.sessions SET expires_at = now() - interval '1 second' WHERE uuid = $1::uuid`, b.Session.UUID)
		r := env.authorize(t, b.access(), authorizeReq(other.slug, "s"))
		r.wantError(t, http.StatusUnauthorized, "unauthenticated", "")
		r.wantNoTokens(t, "expired host")
	})

	t.Run("host token whose profile became unavailable: 401", func(t *testing.T) {
		u := env.register(t)
		b := env.login(t, u)
		env.exec(t, "suspend host profile", `UPDATE profiles SET status = 'suspended' WHERE entity_id = $1`,
			env.personalProfileID(t, env.principalID(t, u.Email)))
		r := env.authorize(t, b.access(), authorizeReq(other.slug, "s"))
		r.wantError(t, http.StatusUnauthorized, "unauthenticated", "")
		if e, ok := r.obj(t)["error"].(map[string]any); ok && e["details"] != nil {
			t.Errorf("the refusal carried details: %s", r.raw)
		}
		r.wantNoTokens(t, "unavailable profile")
	})

	if n := env.scanInt64(t, "children of refused sources", `
SELECT count(*) FROM mod_users.sessions WHERE app_id = $1 AND parent_session_id IS NOT NULL`, other.id); n != 0 {
		t.Errorf("refused sources created %d children of the other app", n)
	}
}

// ---------------------------------------------------------------------------
// 2a. Direct sign-in naming a client app
// ---------------------------------------------------------------------------

// wantDirectSignInRefused requires the refusal of a direct sign-in naming a
// registered client app: 403 forbidden users.direct_sign_in_not_allowed, no
// tokens and no host cookie.
func (r *resp) wantDirectSignInRefused(t *testing.T, what string) {
	t.Helper()
	r.wantError(t, http.StatusForbidden, "forbidden", svc.CodeDirectSignInNotAllowed)
	r.wantNoTokens(t, what)
	r.wantNoHostCookie(t, what)
}

// A registered client app signs in only through authorize and the handoff,
// so its session is always a delegated child that a host logout ends. Every
// direct sign-in naming it is refused before any credential work, on a host
// that issues host cookies.
func TestSecurityMatrix_DirectSignIn(t *testing.T) {
	c := env.seedClient(t, false)
	sessionsOfApp := func(t *testing.T) int64 {
		t.Helper()
		return env.scanInt64(t, "sessions of the client app", `SELECT count(*) FROM mod_users.sessions WHERE app_id = $1`, c.id)
	}

	t.Run("password login: refused", func(t *testing.T) {
		a := env.register(t)
		env.hostSignIn(t, "/v1/auth/login", map[string]string{"email": a.Email, "password": a.Password, "app": c.slug}).
			wantDirectSignInRefused(t, "password login")
		// A wrong password is refused the same way: the app is checked first.
		env.hostSignIn(t, "/v1/auth/login", map[string]string{"email": a.Email, "password": "wrong-" + a.Password, "app": c.slug}).
			wantDirectSignInRefused(t, "password login with a wrong password")
		if n := sessionsOfApp(t); n != 0 {
			t.Errorf("the refused login created %d sessions for the app", n)
		}
	})

	t.Run("email-code verify: refused, and the code still redeems for a host sign-in", func(t *testing.T) {
		a := env.register(t)
		env.verifyRegisteredEmail(t, a)
		seen := env.mail.count(a.Email)
		env.do(t, http.MethodPost, "/v1/auth/email-code/request", "", map[string]string{"email": a.Email}).wantStatus(t, http.StatusNoContent)
		code := env.mail.codeAfter(t, a.Email, seen)
		env.hostSignIn(t, "/v1/auth/email-code/verify", map[string]string{"email": a.Email, "code": code, "app": c.slug}).
			wantDirectSignInRefused(t, "email-code verify")
		if n := sessionsOfApp(t); n != 0 {
			t.Errorf("the refused code sign-in created %d sessions for the app", n)
		}
		// The code was neither consumed nor counted: it signs in to the host,
		// which sets the host cookie (the control for the assertions above).
		r := env.hostSignIn(t, "/v1/auth/email-code/verify", map[string]string{"email": a.Email, "code": code}).wantStatus(t, http.StatusOK)
		tk := r.tok(t)
		if cl := claimsOf(t, tk.access()); !audContains(cl["aud"], env.cfg.Auth.DefaultAudience) {
			t.Errorf("aud = %v, want the host audience", cl["aud"])
		}
		if len(r.hostCookies()) != 2 {
			t.Errorf("the host sign-in set no host cookie: %v", r.header.Values("Set-Cookie"))
		}
	})

	t.Run("register: refused, and no user is created", func(t *testing.T) {
		email := uniq("direct") + "@example.test"
		env.hostSignIn(t, "/v1/auth/register", map[string]string{
			"email": email, "password": testPassword, "given_name": "Test", "family_name": "User", "app": c.slug,
		}).wantDirectSignInRefused(t, "register")
		if n := env.scanInt64(t, "identifiers of the refused registration",
			`SELECT count(*) FROM mod_users.user_identifiers WHERE kind = 'email' AND value_canon = $1`, strings.ToLower(email)); n != 0 {
			t.Errorf("the refused registration created %d identifiers", n)
		}
		if env.mail.count(email) != 0 {
			t.Error("the refused registration sent mail")
		}
		if n := sessionsOfApp(t); n != 0 {
			t.Errorf("the refused registration created %d sessions for the app", n)
		}
	})

	t.Run("guest sign-in: refused, new and returning", func(t *testing.T) {
		newDevice := uniq("device")
		env.hostSignIn(t, "/v1/auth/anonymous", map[string]string{"device_id": newDevice, "app": c.slug}).
			wantDirectSignInRefused(t, "new guest")
		if n := env.scanInt64(t, "guests of the refused device",
			`SELECT count(*) FROM mod_users.cred_anon WHERE device_id = $1`, newDevice); n != 0 {
			t.Errorf("the refused guest sign-in created %d guests", n)
		}

		deviceID := uniq("device")
		var guest tokens
		env.do(t, http.MethodPost, "/v1/auth/anonymous", "", map[string]string{"device_id": deviceID}).
			wantStatus(t, http.StatusCreated).into(t, &guest)
		env.hostSignIn(t, "/v1/auth/anonymous", map[string]string{"device_id": deviceID, "device_token": guest.DeviceToken, "app": c.slug}).
			wantDirectSignInRefused(t, "returning guest")
		if n := sessionsOfApp(t); n != 0 {
			t.Errorf("the refused guest sign-ins created %d sessions for the app", n)
		}
	})

	t.Run("session creation naming the app: refused (defence in depth)", func(t *testing.T) {
		a := env.register(t)
		principal := env.principalID(t, a.Email)
		cred := env.scanInt64(t, "password credential", `
SELECT c.id FROM mod_users.credentials c WHERE c.principal_id = $1 AND c.kind = 'password'`, principal)
		in := svc.StartSessionInput{PrincipalID: principal, AppID: c.id, Factors: []svc.Factor{{CredentialID: cred}}}
		for name, create := range map[string]func(tx pgx.Tx) error{
			"StartSessionInTx": func(tx pgx.Tx) error {
				_, err := env.sessions.StartSessionInTx(context.Background(), tx, in)
				return err
			},
			"CreateSessionInTx": func(tx pgx.Tx) error {
				_, err := env.sessions.CreateSessionInTx(context.Background(), tx, in)
				return err
			},
		} {
			err := pgx.BeginFunc(context.Background(), env.pool, create)
			if !errors.Is(err, svc.ErrDirectSignInNotAllowed) {
				t.Errorf("%s with the client app: err = %v, want ErrDirectSignInNotAllowed", name, err)
			}
		}
		if n := sessionsOfApp(t); n != 0 {
			t.Errorf("the refused session creation left %d sessions for the app", n)
		}
	})

	t.Run("registering an origin ends the app's live direct sessions", func(t *testing.T) {
		slug := uniq("later-client-")
		env.seedApp(t, slug, false)
		a := env.register(t)
		direct := env.loginRaw(t, a.Email, a.Password, map[string]string{"app": slug}).wantStatus(t, http.StatusOK).tok(t)
		env.do(t, http.MethodGet, "/v1/session", direct.access(), nil).wantStatus(t, http.StatusOK)

		env.registerOrigins(t, slug, "https://"+slug+".example.test")

		r := env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(direct))
		r.wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
		r.wantNoTokens(t, "refresh of a direct session after the app became a client app")
		env.do(t, http.MethodGet, "/v1/session", direct.access(), nil).wantError(t, http.StatusUnauthorized, "users.session_revoked", "")

		// Registering the same origin again changes nothing.
		env.registerOrigins(t, slug, "https://"+slug+".example.test")
	})

	t.Run("OIDC sign-in carries no app: a host-audience session", func(t *testing.T) {
		pid := env.addProvider(t, config.Provider{JITMode: config.JITModeBYO})
		env.idpReturns(t, idpIdentity(uniq("direct")+"@example.test", true), auth.StatePayload{})
		status, frag, loc := env.callback(t, pid)
		if status != http.StatusFound || frag.Get("handoff") == "" {
			t.Fatalf("callback = %d %q", status, loc)
		}
		tk := env.hostSignIn(t, "/v1/auth/handoff", handoffBody(frag.Get("handoff"))).wantStatus(t, http.StatusOK).tok(t)
		if cl := claimsOf(t, tk.access()); !audContains(cl["aud"], env.cfg.Auth.DefaultAudience) {
			t.Errorf("aud = %v, want the host audience %s", cl["aud"], env.cfg.Auth.DefaultAudience)
		}
		if row := env.sessionRow(t, tk.Session.UUID); row.AppID.Valid || row.ParentSessionID.Valid {
			t.Errorf("the OIDC session carries app %v, parent %v; want neither", row.AppID, row.ParentSessionID)
		}
	})
}

// ---------------------------------------------------------------------------
// 3. Audience confusion
// ---------------------------------------------------------------------------

func TestSecurityMatrix_AudienceConfusion(t *testing.T) {
	appA := env.seedClient(t, false)
	appB := env.seedClient(t, false)
	a := env.register(t)
	host := env.login(t, a)
	childA := env.delegate(t, host.access(), appA)
	childB := env.delegate(t, host.access(), appB)

	verifier, err := auth.NewLocalVerifier(context.Background(), env.cfg.LocalAuth)
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	bearer := func(tok string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/v1/x", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		return r
	}
	// A token for an audience no app registered, on a live host session.
	ghost, _, err := auth.IssueSessionToken(env.signer, auth.SessionTokenParams{
		Issuer: integIssuer, Audience: uniq("ghost-"),
		PrincipalUUID: mustUUID(t, env.entityUUID(t, env.principalID(t, a.Email))), SessionUUID: mustUUID(t, host.Session.UUID),
		ProfileUUID: mustUUID(t, host.Profile.UUID), ACR: 1, AMR: []string{"pwd"},
		AuthTime: time.Now(), TTL: 5 * time.Minute, SessionExpiresAt: time.Now().Add(30 * time.Minute),
	}, time.Now())
	if err != nil {
		t.Fatalf("issue unknown-audience token: %v", err)
	}

	t.Run("app A's token at app B's authenticator: refused", func(t *testing.T) {
		authnB := auth.NewAuthenticator(env.pool, verifier, clientAppAuthConfig(t, appB.slug))
		if _, err := authnB.Authenticate(bearer(childA.access())); !errorsIs(err, auth.ErrInvalidToken) {
			t.Errorf("app A's token at app B: err = %v, want ErrInvalidToken", err)
		}
		if _, err := authnB.AuthenticateSessionRoute(bearer(childA.access())); !errorsIs(err, auth.ErrInvalidToken) {
			t.Errorf("app A's token at app B's session route: err = %v, want ErrInvalidToken", err)
		}
		// The control: app B's own token is accepted by app B's authenticator.
		if _, err := authnB.Authenticate(bearer(childB.access())); err != nil {
			t.Errorf("app B's own token at app B: %v", err)
		}
	})

	t.Run("host token at a client app: refused", func(t *testing.T) {
		authnA := auth.NewAuthenticator(env.pool, verifier, clientAppAuthConfig(t, appA.slug))
		if _, err := authnA.Authenticate(bearer(host.access())); !errorsIs(err, auth.ErrInvalidToken) {
			t.Errorf("the host's token at a client app: err = %v, want ErrInvalidToken", err)
		}
	})

	t.Run("app A's token at the host's non-session routes: refused with an empty accepted-audience list", func(t *testing.T) {
		if len(env.cfg.Auth.AcceptedAudiences) != 0 {
			t.Fatalf("the host pins AcceptedAudiences %v; the case needs it empty", env.cfg.Auth.AcceptedAudiences)
		}
		for _, path := range []string{"/v1/me", "/v1/principals", "/v1/probe"} {
			env.do(t, http.MethodGet, path, childA.access(), nil).wantError(t, http.StatusUnauthorized, "unauthorized", "")
		}
	})

	t.Run("unknown audience: refused at the host on every route", func(t *testing.T) {
		for _, path := range []string{"/v1/session", "/v1/me", "/v1/probe"} {
			env.do(t, http.MethodGet, path, ghost, nil).wantError(t, http.StatusUnauthorized, "unauthorized", "")
		}
		authn := auth.NewAuthenticator(env.pool, verifier, env.cfg.Auth)
		if _, err := authn.AuthenticateSessionRoute(bearer(ghost)); !errorsIs(err, auth.ErrInvalidToken) {
			t.Errorf("unknown audience on a session route: err = %v, want ErrInvalidToken", err)
		}
		authnB := auth.NewAuthenticator(env.pool, verifier, clientAppAuthConfig(t, appB.slug))
		if _, err := authnB.Authenticate(bearer(ghost)); !errorsIs(err, auth.ErrInvalidToken) {
			t.Errorf("unknown audience at a client app: err = %v, want ErrInvalidToken", err)
		}
	})
}

// ---------------------------------------------------------------------------
// 4. Client-credentials gate
// ---------------------------------------------------------------------------

func TestSecurityMatrix_ClientCredentialsGate(t *testing.T) {
	sa := env.seedServiceAccount(t)
	slug := uniq("sec-peer-")
	appID := env.seedApp(t, slug, true)
	body := clientCredentials(sa)
	body["app"] = slug

	// Mint for an invite-only app without the grant: refused.
	r := env.do(t, http.MethodPost, "/v1/auth/token", "", body)
	r.wantError(t, http.StatusForbidden, "users.app_login_not_granted", "")
	r.wantNoTokens(t, "mint without the grant")

	// With the grant: issued for the app and usable.
	env.grantLogin(t, sa.ProfileID, appID)
	tk := env.do(t, http.MethodPost, "/v1/auth/token", "", body).wantStatus(t, http.StatusOK).tok(t)
	if cl := claimsOf(t, tk.access()); !audContains(cl["aud"], slug) || cl["cid"] == nil {
		t.Fatalf("claims = %v, want aud %s and a cid", cl, slug)
	}
	if status, _ := env.probe(t, "/v1/probe", tk.access()); status != http.StatusOK {
		t.Fatalf("the granted cid token = %d, want 200", status)
	}

	// The grant removed: the issued token is refused on the next request.
	env.exec(t, "remove grant", `DELETE FROM grants WHERE actor_id = $1 AND target_id = $2`, sa.ProfileID, appID)
	env.do(t, http.MethodGet, "/v1/probe", tk.access(), nil).
		wantError(t, http.StatusUnauthorized, "users.profile_unavailable", "app_login_not_granted")
	// And a new mint is refused again.
	env.do(t, http.MethodPost, "/v1/auth/token", "", body).wantError(t, http.StatusForbidden, "users.app_login_not_granted", "")
}

// ---------------------------------------------------------------------------
// 5. Access gate
// ---------------------------------------------------------------------------

func TestSecurityMatrix_AccessGate(t *testing.T) {
	c := env.seedClient(t, true)
	a := env.register(t)
	host := a.tk
	personal := env.personalProfileID(t, env.principalID(t, a.Email))

	t.Run("authorize refused without the login grant", func(t *testing.T) {
		r := env.authorize(t, host.access(), authorizeReq(c.slug, "s"))
		r.wantError(t, http.StatusForbidden, "forbidden", "users.app_login_not_granted")
		r.wantNoTokens(t, "authorize without the grant")
		if n := env.childRows(t, host.Session.UUID, c.id); n != 0 {
			t.Fatalf("a refused authorize left %d child rows", n)
		}
	})

	t.Run("redemption refused when the grant is removed after authorize", func(t *testing.T) {
		env.grantLogin(t, personal, c.id)
		_, code, _ := env.authorize(t, host.access(), authorizeReq(c.slug, "s")).redirect(t)
		env.exec(t, "remove grant", `DELETE FROM grants WHERE actor_id = $1 AND target_id = $2`, personal, c.id)
		r := env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code))
		r.wantError(t, http.StatusUnauthorized, "users.profile_unavailable", "app_login_not_granted")
		r.wantNoTokens(t, "redemption without the grant")
		env.wantSpentAndUnminted(t, "redemption without the grant", code)
		// The refusal spent the code: restoring the grant does not revive it.
		env.grantLogin(t, personal, c.id)
		r = env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code))
		r.wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
		r.wantNoTokens(t, "retry after the grant is restored")
		env.wantSpentAndUnminted(t, "retry after the grant is restored", code)
		env.exec(t, "remove grant", `DELETE FROM grants WHERE actor_id = $1 AND target_id = $2`, personal, c.id)
	})

	t.Run("redemption refused with step-up required spends the code and mints nothing", func(t *testing.T) {
		env.grantLogin(t, personal, c.id)
		defer env.exec(t, "remove grant", `DELETE FROM grants WHERE actor_id = $1 AND target_id = $2`, personal, c.id)
		_, code, _ := env.authorize(t, host.access(), authorizeReq(c.slug, "s")).redirect(t)
		// The login operation now demands a fresher authentication than the
		// child session carries.
		env.setLoginMaxAuthAge(t, "10 minutes")
		env.exec(t, "age the child's auth_time", `
UPDATE mod_users.sessions SET auth_time = now() - interval '1 hour'
 WHERE parent_session_id = (SELECT id FROM mod_users.sessions WHERE uuid = $1::uuid) AND app_id = $2`, host.Session.UUID, c.id)
		r := env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code))
		r.wantAction(t, http.StatusConflict, "users.step_up_required")
		r.wantNoTokens(t, "step-up refusal at redemption")
		env.wantSpentAndUnminted(t, "step-up refusal at redemption", code)
		r = env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code))
		r.wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
		r.wantNoTokens(t, "retry after a step-up refusal")
		env.wantSpentAndUnminted(t, "retry after a step-up refusal", code)
	})

	t.Run("child requests refused on the next request after the grant is removed", func(t *testing.T) {
		env.grantLogin(t, personal, c.id)
		child := env.delegate(t, host.access(), c)
		env.do(t, http.MethodGet, "/v1/session", child.access(), nil).wantStatus(t, http.StatusOK)
		env.exec(t, "remove grant", `DELETE FROM grants WHERE actor_id = $1 AND target_id = $2`, personal, c.id)
		env.do(t, http.MethodGet, "/v1/session", child.access(), nil).
			wantError(t, http.StatusUnauthorized, "users.profile_unavailable", "app_login_not_granted")
		env.do(t, http.MethodPost, "/v1/session/fork", child.access(), nil).wantStatus(t, http.StatusUnauthorized)
	})
}

// ---------------------------------------------------------------------------
// 6. CORS
// ---------------------------------------------------------------------------

// corsHost wraps the stack's router in the host's CORS middleware with the
// client-origin registry over the stack's database and staticOrigins as
// CORS_ORIGINS.
func corsHost(staticOrigins string) http.Handler {
	cfg := &config.Config{
		DeployMode: config.DeployModeServerless,
		Server:     config.ServerConfig{Addr: ":0", CORSOrigins: staticOrigins},
	}
	cfg.SetClientOriginLookup(server.NewClientOriginLookup(env.pool))
	_, r := server.New(cfg)
	r.Mount("/", env.handler)
	return r
}

// corsCall issues one request through h with the Origin and extra headers; a
// preflight is an OPTIONS request naming the method it asks about.
func corsCall(h http.Handler, method, path, origin, token string, body string, extra map[string]string) *resp {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return &resp{status: rec.Code, header: rec.Header(), raw: rec.Body.Bytes()}
}

func corsPreflight(h http.Handler, path, origin string) *resp {
	return corsCall(h, http.MethodOptions, path, origin, "", "", map[string]string{
		"Access-Control-Request-Method":  http.MethodPost,
		"Access-Control-Request-Headers": "authorization, content-type",
		"Sec-Fetch-Site":                 "cross-site",
	})
}

// wantNoCORS fails when the response carries any CORS header.
func (r *resp) wantNoCORS(t *testing.T, what string) {
	t.Helper()
	for k := range r.header {
		if strings.HasPrefix(strings.ToLower(k), "access-control-") {
			t.Errorf("%s: carries %s: %q", what, k, r.header.Values(k))
		}
	}
}

// wantCORSFor fails unless the response allows exactly origin, without
// credentials.
func (r *resp) wantCORSFor(t *testing.T, what, origin string) {
	t.Helper()
	if got := r.header.Get("Access-Control-Allow-Origin"); got != origin {
		t.Errorf("%s: Access-Control-Allow-Origin = %q, want %q", what, got, origin)
	}
	if got := r.header.Values("Access-Control-Allow-Credentials"); len(got) != 0 {
		t.Errorf("%s: Access-Control-Allow-Credentials = %q for a client origin, want none", what, got)
	}
}

func TestSecurityMatrix_CORS(t *testing.T) {
	const staticOrigin = "https://static-admin.example.test"
	c := env.seedClient(t, false)
	archived := env.seedClient(t, false)
	a := env.register(t)
	host := a.tk
	child := env.delegate(t, host.access(), c)
	h := corsHost(staticOrigin)
	cross := map[string]string{"Sec-Fetch-Site": "cross-site"}

	// The routes a registered origin may call, with their method.
	routes := []struct{ name, method, path string }{
		{"token", http.MethodPost, "/v1/auth/token"},
		{"handoff", http.MethodPost, "/v1/auth/handoff"},
		{"session", http.MethodGet, "/v1/session"},
		{"session logout", http.MethodPost, "/v1/session/logout"},
		{"session fork", http.MethodPost, "/v1/session/fork"},
	}

	t.Run("unregistered origin: no CORS headers on token, handoff and session routes", func(t *testing.T) {
		for _, origin := range []string{
			"https://evil.example.test", "null", strings.ToUpper(c.origin), c.origin + "/path", "http://" + strings.TrimPrefix(c.origin, "https://"),
		} {
			for _, rt := range routes {
				corsPreflight(h, rt.path, origin).wantNoCORS(t, "preflight "+rt.name+" from "+origin)
				// An invalid bearer: the call is refused, so it ends no session.
				corsCall(h, rt.method, rt.path, origin, "not-a-token", "{}", cross).wantNoCORS(t, rt.name+" from "+origin)
			}
		}
	})

	t.Run("registered origin: CORS on token, handoff and session routes, never with credentials", func(t *testing.T) {
		for _, rt := range routes {
			p := corsPreflight(h, rt.path, c.origin)
			p.wantCORSFor(t, "preflight "+rt.name, c.origin)
			if got := p.header.Get("Access-Control-Allow-Methods"); !strings.Contains(got, http.MethodPost) {
				t.Errorf("preflight %s: Allow-Methods = %q", rt.name, got)
			}
		}
		// Actual requests: a real code redemption from the client's origin, and
		// the session routes with the child's token.
		_, code, _ := env.authorize(t, host.access(), authorizeReq(c.slug, "s")).redirect(t)
		raw := `{"code":"` + code + `","verifier":"` + handoffVerifier + `"}`
		r := corsCall(h, http.MethodPost, "/v1/auth/handoff", c.origin, "", raw, cross).wantStatus(t, http.StatusOK)
		r.wantCORSFor(t, "handoff", c.origin)
		corsCall(h, http.MethodGet, "/v1/session", c.origin, child.access(), "", cross).wantStatus(t, http.StatusOK).
			wantCORSFor(t, "session", c.origin)
		corsCall(h, http.MethodPost, "/v1/auth/token", c.origin, "", `{}`, cross).wantCORSFor(t, "token", c.origin)
	})

	t.Run("registered origin: no CORS headers on any other route", func(t *testing.T) {
		for _, rt := range []struct{ name, method, path string }{
			{"login", http.MethodPost, "/v1/auth/login"},
			{"register", http.MethodPost, "/v1/auth/register"},
			{"me", http.MethodGet, "/v1/me"},
			{"principals", http.MethodGet, "/v1/principals"},
			{"authorize", http.MethodPost, "/v1/session/authorize"},
		} {
			corsPreflight(h, rt.path, c.origin).wantNoCORS(t, "preflight "+rt.name)
			corsCall(h, rt.method, rt.path, c.origin, child.access(), "{}", cross).wantNoCORS(t, rt.name)
		}
	})

	t.Run("registered origin also in the static list: still no CORS headers off the client routes", func(t *testing.T) {
		both := corsHost(staticOrigin + "," + c.origin)
		corsPreflight(both, "/v1/me", c.origin).wantNoCORS(t, "preflight /v1/me")
		corsCall(both, http.MethodGet, "/v1/me", c.origin, child.access(), "", cross).wantNoCORS(t, "/v1/me")
		corsCall(both, http.MethodPost, "/v1/session/authorize", c.origin, host.access(), "{}", cross).wantNoCORS(t, "authorize")
	})

	t.Run("static origin: decided by the static policy alone, not by the registry", func(t *testing.T) {
		p := corsPreflight(h, "/v1/auth/handoff", staticOrigin)
		if got := p.header.Get("Access-Control-Allow-Origin"); got != staticOrigin {
			t.Errorf("Allow-Origin = %q, want the static origin %q", got, staticOrigin)
		}
		// The registry never extends the static policy to a client origin.
		if got := corsPreflight(h, "/v1/me", c.origin).header.Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("a client origin got Allow-Origin %q off the client routes", got)
		}
	})

	t.Run("archived app: its origin is no longer registered", func(t *testing.T) {
		corsPreflight(h, "/v1/auth/handoff", archived.origin).wantCORSFor(t, "before archive", archived.origin)
		env.exec(t, "archive app", `UPDATE entities SET archived_at = now() WHERE id = $1`, archived.id)
		corsPreflight(h, "/v1/auth/handoff", archived.origin).wantNoCORS(t, "preflight after archive")
		corsCall(h, http.MethodPost, "/v1/auth/handoff", archived.origin, "", `{}`, cross).wantNoCORS(t, "handoff after archive")
	})

	t.Run("a removed origin is refused on the next request", func(t *testing.T) {
		d := env.seedClient(t, false)
		corsPreflight(h, "/v1/session", d.origin).wantCORSFor(t, "registered", d.origin)
		env.exec(t, "remove origin", `DELETE FROM mod_users.app_client_origins WHERE app_id = $1`, d.id)
		corsPreflight(h, "/v1/session", d.origin).wantNoCORS(t, "after removal")
	})
}

// ---------------------------------------------------------------------------
// 7. Host cookie
// ---------------------------------------------------------------------------

func TestSecurityMatrix_HostCookie(t *testing.T) {
	c := env.seedClient(t, false)

	t.Run("attributes on set and clear: HttpOnly, Secure, SameSite=Strict, scoped Paths, no Domain", func(t *testing.T) {
		a, cookie := env.registerHost(t) // asserts the attributes on set
		if len(cookie) != 43 {
			t.Fatalf("cookie value length = %d, want 43", len(cookie))
		}
		env.hostCall(t, "/v1/session/logout", a.tk.access(), map[string]any{}, sameOrigin, cookie).
			wantStatus(t, http.StatusNoContent).wantHostCookieCleared(t) // and on clear
	})

	t.Run("ignored on every route but authorize and logout, and never yields an access token", func(t *testing.T) {
		_, cookie := env.registerHost(t)
		for _, rt := range []struct{ method, path string }{
			{http.MethodGet, "/v1/session"}, {http.MethodPost, "/v1/session/switch"}, {http.MethodPost, "/v1/session/fork"},
			{http.MethodPost, "/v1/session/step-up/password"}, {http.MethodGet, "/v1/me"}, {http.MethodGet, "/v1/principals"},
			{http.MethodGet, "/v1/probe"}, {http.MethodPost, "/v1/impersonations"}, {http.MethodGet, "/v1/parties"},
			{http.MethodGet, "/v1/authz/operations"},
		} {
			r := env.withCookies(t, rt.method, rt.path, cookie)
			if r.status != http.StatusUnauthorized && r.status != http.StatusNotFound && r.status != http.StatusMethodNotAllowed {
				t.Errorf("%s %s with only the host cookie = %d, want a refusal; body=%s", rt.method, rt.path, r.status, r.raw)
			}
			r.wantNoTokens(t, rt.method+" "+rt.path)
		}
		// The unauthenticated routes answer their own shape, never a token for the cookie.
		for _, path := range []string{"/v1/auth/token", "/v1/auth/handoff", "/v1/auth/login"} {
			r := env.withCookies(t, http.MethodPost, path, cookie)
			if r.status < 400 || r.status >= 500 {
				t.Errorf("POST %s with only the host cookie = %d, want a 4xx", path, r.status)
			}
			r.wantNoTokens(t, path)
		}
		// A refresh grant needs the refresh token; the cookie is no substitute.
		r := env.hostCall(t, "/v1/auth/token", "", map[string]string{"grant_type": "refresh_token"}, sameOrigin, cookie).
			wantStatus(t, http.StatusBadRequest)
		if strings.Contains(string(r.raw), `"access_token"`) {
			t.Errorf("a refresh with only the cookie answered a token: %s", r.raw)
		}
	})

	t.Run("foreign-origin cookie-authenticated authorize: refused", func(t *testing.T) {
		a, cookie := env.registerHost(t)
		for name, headers := range map[string]map[string]string{
			"cross-site":                             {"Sec-Fetch-Site": "cross-site"},
			"same-site sibling":                      {"Sec-Fetch-Site": "same-site"},
			"foreign Origin":                         {"Origin": "https://evil.example.test"},
			"null Origin":                            {"Origin": "null"},
			"no fetch metadata":                      {},
			"form content type":                      {"Sec-Fetch-Site": "same-origin", "Content-Type": "application/x-www-form-urlencoded"},
			"cross-site but the client's own Origin": {"Sec-Fetch-Site": "cross-site", "Origin": c.origin},
		} {
			r := env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "s"), headers, cookie)
			if r.status != http.StatusForbidden {
				t.Errorf("%s: authorize = %d, want 403; body=%s", name, r.status, r.raw)
			}
			r.wantNoTokens(t, name)
		}
		if n := env.childRows(t, a.tk.Session.UUID, c.id); n != 0 {
			t.Fatalf("refused authorizes created %d children", n)
		}
		// The two-step confirmation: without confirm the cookie path issues no code.
		r := env.hostCall(t, "/v1/session/authorize", "", authorizeReq(c.slug, "s"), sameOrigin, cookie).wantStatus(t, http.StatusOK)
		var conf confirmation
		r.into(t, &conf)
		if !conf.ConfirmationRequired {
			t.Fatalf("authorize without confirm = %s, want confirmation_required", r.raw)
		}
		r.wantNoTokens(t, "confirmation")
		if strings.Contains(string(r.raw), `"code"`) {
			t.Errorf("the confirmation carries a code: %s", r.raw)
		}
	})

	t.Run("cleared on host logout, and the cleared session's cookie resolves to nothing", func(t *testing.T) {
		a, cookie := env.registerHost(t)
		env.hostCall(t, "/v1/session/logout", "", map[string]any{}, sameOrigin, cookie).wantStatus(t, http.StatusNoContent).wantHostCookieCleared(t)
		if env.cookieDigestOf(t, a.tk.Session.UUID) != nil {
			t.Error("the cookie reference survived logout")
		}
		env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "s"), sameOrigin, cookie).wantError(t, http.StatusUnauthorized, "unauthenticated", "")
	})

	t.Run("a revoked or expired session's cookie resolves to nothing", func(t *testing.T) {
		a, cookie := env.registerHost(t)
		env.exec(t, "revoke", `UPDATE mod_users.sessions SET revoked_at = now(), revoke_reason = 'admin' WHERE uuid = $1::uuid`, a.tk.Session.UUID)
		env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "s"), sameOrigin, cookie).wantError(t, http.StatusUnauthorized, "unauthenticated", "")
		env.hostCall(t, "/v1/session/logout", "", map[string]any{}, sameOrigin, cookie).wantError(t, http.StatusUnauthorized, "unauthenticated", "")

		b, cookie := env.registerHost(t)
		env.exec(t, "expire", `UPDATE mod_users.sessions SET expires_at = now() - interval '1 second' WHERE uuid = $1::uuid`, b.tk.Session.UUID)
		env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "s"), sameOrigin, cookie).wantError(t, http.StatusUnauthorized, "unauthenticated", "")
	})

	t.Run("a session of another audience never gets a cookie", func(t *testing.T) {
		a := env.register(t)
		// An app with no registered origin is a valid sign-in target, and its
		// audience is not the host's.
		slug := uniq("sec-other-")
		env.seedApp(t, slug, false)
		r := env.hostSignIn(t, "/v1/auth/login", map[string]string{"email": a.Email, "password": a.Password, "app": slug}).wantStatus(t, http.StatusOK)
		r.wantNoHostCookie(t, "another audience's sign-in")
	})
}

// ---------------------------------------------------------------------------
// 8. Cascade and lifetime
// ---------------------------------------------------------------------------

func TestSecurityMatrix_CascadeAndLifetime(t *testing.T) {
	ca := env.seedClient(t, false)
	cb := env.seedClient(t, false)

	t.Run("host logout ends both children on their next request and their next refresh", func(t *testing.T) {
		a := env.register(t)
		host := env.login(t, a)
		childA := env.delegate(t, host.access(), ca)
		childB := env.delegate(t, host.access(), cb)
		env.do(t, http.MethodPost, "/v1/session/logout", host.access(), nil).wantStatus(t, http.StatusNoContent)
		for _, ch := range []tokens{childA, childB} {
			env.do(t, http.MethodGet, "/v1/session", ch.access(), nil).wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
			r := env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(ch))
			r.wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
			r.wantNoTokens(t, "refresh after the host logout")
		}
	})

	t.Run("child logout leaves the parent and the sibling live", func(t *testing.T) {
		a := env.register(t)
		host := env.login(t, a)
		childA := env.delegate(t, host.access(), ca)
		childB := env.delegate(t, host.access(), cb)
		env.do(t, http.MethodPost, "/v1/session/logout", childA.access(), nil).wantStatus(t, http.StatusNoContent)
		env.do(t, http.MethodGet, "/v1/session", childA.access(), nil).wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
		if status, _ := env.probe(t, "/v1/probe", host.access()); status != http.StatusOK {
			t.Errorf("the parent after a child logout = %d, want live", status)
		}
		env.do(t, http.MethodGet, "/v1/session", childB.access(), nil).wantStatus(t, http.StatusOK)
		env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(childB)).wantStatus(t, http.StatusOK)
	})

	t.Run("credential revocation ends the children", func(t *testing.T) {
		a := env.register(t)
		env.verifyRegisteredEmail(t, a)
		host := env.login(t, a)
		child := env.delegate(t, host.access(), ca)
		pw := env.credentialUUID(t, host.access(), "password")
		env.do(t, http.MethodDelete, "/v1/me/credentials/"+pw, host.access(), nil).wantStatus(t, http.StatusNoContent)
		env.do(t, http.MethodGet, "/v1/session", child.access(), nil).wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
		env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(child)).wantStatus(t, http.StatusUnauthorized)
	})

	t.Run("principal disable ends the children", func(t *testing.T) {
		admin := env.register(t)
		opTok, _ := env.makeOperator(t, admin)
		victim := env.register(t)
		host := env.login(t, victim)
		child := env.delegate(t, host.access(), ca)
		vUUID := env.entityUUID(t, env.principalID(t, victim.Email))
		env.do(t, http.MethodPost, "/v1/principals/"+vUUID+"/disable", opTok.access(), map[string]string{"reason": "test"}).wantStatus(t, http.StatusOK)
		env.do(t, http.MethodGet, "/v1/session", child.access(), nil).wantStatus(t, http.StatusUnauthorized)
		env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(child)).wantStatus(t, http.StatusUnauthorized)
	})

	t.Run("a child never outlives its parent", func(t *testing.T) {
		a := env.register(t)
		host := env.login(t, a)
		child := env.delegate(t, host.access(), ca)
		parentRow, childRow := env.sessionRow(t, host.Session.UUID), env.sessionRow(t, child.Session.UUID)
		if childRow.ExpiresAt.Time.After(parentRow.ExpiresAt.Time) {
			t.Fatalf("child expires %v after its parent %v", childRow.ExpiresAt.Time, parentRow.ExpiresAt.Time)
		}
		// A refresh does not extend the child past the parent.
		refreshed := env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(child)).wantStatus(t, http.StatusOK).tok(t)
		if row := env.sessionRow(t, child.Session.UUID); row.ExpiresAt.Time.After(parentRow.ExpiresAt.Time) {
			t.Errorf("a refreshed child expires %v after its parent %v", row.ExpiresAt.Time, parentRow.ExpiresAt.Time)
		}
		// The schema refuses an extension past the parent.
		_, err := env.pool.Exec(context.Background(),
			`UPDATE mod_users.sessions SET expires_at = $2 WHERE uuid = $1::uuid`, child.Session.UUID, parentRow.ExpiresAt.Time.Add(time.Second))
		wantMF101(t, "extending a child past its parent", err)
		// A parent that expires takes the child with it, though the child row is untouched.
		env.exec(t, "expire parent", `UPDATE mod_users.sessions SET expires_at = now() - interval '1 second' WHERE uuid = $1::uuid`, host.Session.UUID)
		env.do(t, http.MethodGet, "/v1/session", refreshed.access(), nil).wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
		env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(refreshed)).wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
	})
}

// ---------------------------------------------------------------------------
// 9. Restricted role
// ---------------------------------------------------------------------------

func TestSecurityMatrix_RestrictedRole(t *testing.T) {
	ctx := context.Background()
	userAcct := env.register(t)
	user := env.principalID(t, userAcct.Email)
	profile := env.personalProfileID(t, user)
	cred := env.scanInt64(t, "password credential",
		`SELECT id FROM mod_users.credentials WHERE principal_id = $1 AND kind = 'password'`, user)
	appSlug := uniq("sec-role-app-")
	app := env.seedApp(t, appSlug, false)
	userUUID, profileUUID := env.entityUUID(t, user), env.profileUUID(t, profile)

	// Two parties with an 'authorized' credential rule: the credential is
	// authorized for one, and not for the other.
	okParty := env.seedParty(t, uniq("sec-role-ok-"))
	noParty := env.seedParty(t, uniq("sec-role-no-"))
	for _, p := range []int64{okParty, noParty} {
		env.exec(t, "party policy",
			`INSERT INTO mod_users.party_authn_policies (party_id, credential_rule, min_acr) VALUES ($1, 'authorized', 1)`, p)
	}
	env.exec(t, "authorize credential",
		`INSERT INTO mod_users.credential_party_authorizations (credential_id, party_id, authorized_by_profile_id) VALUES ($1, $2, $3)`,
		cred, okParty, profile)
	okRow := env.entityOf(t, env.pool, "organization", &okParty)
	noRow := env.entityOf(t, env.pool, "organization", &noParty)
	for _, row := range []int64{okRow, noRow} {
		env.exec(t, "read grant", `INSERT INTO grants (actor_id, operation_id, target_id, granted_by) VALUES ($1, $2, $3, NULL)`,
			profile, env.opID(t, "read"), row)
	}

	parent, child, childUUID := delegatedPair(t, user, app, cred)
	role := newRestrictedAppPool(t, true)

	verifier, err := auth.NewLocalVerifier(ctx, env.cfg.LocalAuth)
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	authn := auth.NewAuthenticator(role, verifier, clientAppAuthConfig(t, appSlug))
	az := localAuthz.New(authzdb.New(role), env.opReg, role)
	childToken, _, err := auth.IssueSessionToken(env.signer, auth.SessionTokenParams{
		Issuer: integIssuer, Audience: appSlug,
		PrincipalUUID: mustUUID(t, userUUID), SessionUUID: mustUUID(t, childUUID), ProfileUUID: mustUUID(t, profileUUID),
		ACR: 1, AMR: []string{"pwd"}, AuthTime: time.Now(), TTL: 5 * time.Minute, SessionExpiresAt: time.Now().Add(30 * time.Minute),
	}, time.Now())
	if err != nil {
		t.Fatalf("issue child token: %v", err)
	}
	actor := opctx.WithAuthContext(ctx, opctx.AuthContext{
		PrincipalID: user, ProfileID: profile, SessionID: child, ACR: 1, AuthTime: time.Now(),
	})
	authenticate := func() error {
		r := httptest.NewRequest(http.MethodGet, "/v1/x", nil)
		r.Header.Set("Authorization", "Bearer "+childToken)
		_, err := authn.Authenticate(r)
		return err
	}
	// listed runs the organization access function as the role in a
	// transaction bound to the acting context, as a production list does.
	listed := func(t *testing.T) map[int64]bool {
		t.Helper()
		opIDs, err := env.opReg.SatisfiedBy("read")
		if err != nil {
			t.Fatalf("SatisfiedBy: %v", err)
		}
		tx, err := role.Begin(ctx)
		if err != nil {
			t.Fatalf("begin as the role: %v", err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck // read-only
		if err := authzsetup.BindAuthInputs(actor, tx); err != nil {
			t.Fatalf("BindAuthInputs: %v", err)
		}
		rows, err := tx.Query(ctx, `SELECT entity_id FROM accessible_organization_ids_for_actor($1, $2::int[])`, profile, opIDs)
		if err != nil {
			t.Fatalf("list as the role: %v", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			t.Fatalf("collect list: %v", err)
		}
		out := make(map[int64]bool, len(ids))
		for _, id := range ids {
			out[id] = true
		}
		return out
	}

	t.Run("the role holds no session-table read and no mod_users write", func(t *testing.T) {
		var n int64
		err := role.QueryRow(ctx, `SELECT count(*) FROM mod_users.sessions`).Scan(&n)
		if code, _ := pgCode(err); code != "42501" {
			t.Errorf("SELECT on mod_users.sessions: err = %v, want 42501", err)
		}
		if _, err := role.Exec(ctx, `UPDATE mod_users.users SET is_guest = is_guest WHERE false`); err == nil {
			t.Error("UPDATE on mod_users.users succeeded for the role")
		}
	})

	t.Run("the role reads no OIDC client secret and no client-origin registry", func(t *testing.T) {
		var secret *string
		err := role.QueryRow(ctx, `SELECT client_secret FROM mod_users.oidc_providers LIMIT 1`).Scan(&secret)
		if code, _ := pgCode(err); code != "42501" {
			t.Errorf("SELECT client_secret FROM mod_users.oidc_providers: err = %v, want 42501", err)
		}
		var n int64
		err = role.QueryRow(ctx, `SELECT count(*) FROM mod_users.app_client_origins`).Scan(&n)
		if code, _ := pgCode(err); code != "42501" {
			t.Errorf("SELECT on mod_users.app_client_origins: err = %v, want 42501", err)
		}
	})

	t.Run("a remote-mode boot succeeds under the role", func(t *testing.T) {
		st, err := composeStack(ctx, role, clientAppConfig(t, appSlug), false, false)
		if err != nil {
			t.Fatalf("compose a client app over the role: %v", err)
		}
		if !st.onboarding.IsRemoteHost() {
			t.Fatal("the composed stack is not a client app")
		}
		if err := st.onboarding.ApplyDBOverridesToOAuth(ctx); err != nil {
			t.Errorf("ApplyDBOverridesToOAuth on the client app: %v", err)
		}
	})

	t.Run("live child: authenticator, authorizer, party-gated authorization and list succeed", func(t *testing.T) {
		if err := authenticate(); err != nil {
			t.Fatalf("Authenticate as the role: %v", err)
		}
		if err := az.Authorize(actor, "read", &okRow); err != nil {
			t.Errorf("party-gated Authorize for a party the factor is authorized for: %v", err)
		}
		if err := az.Authorize(actor, "read", &noRow); !errors.Is(err, localAuthz.ErrForbidden) {
			t.Errorf("party-gated Authorize for a party the factor is not authorized for = %v, want ErrForbidden", err)
		}
		got := listed(t)
		if !got[okRow] {
			t.Errorf("the list omits the authorized party's row")
		}
		if got[noRow] {
			t.Errorf("the list includes the unauthorized party's row")
		}
	})

	t.Run("revoked parent: authenticator, authorizer and list fail", func(t *testing.T) {
		env.exec(t, "revoke parent",
			`UPDATE mod_users.sessions SET revoked_at = now(), revoke_reason = 'logout' WHERE id = $1`, parent)
		var nl *auth.NotLiveError
		if err := authenticate(); !errors.As(err, &nl) || nl.Status != "parent_session_ended" {
			t.Errorf("Authenticate = %v, want NotLiveError parent_session_ended", err)
		}
		if err := az.Authorize(actor, "read", &okRow); !errors.Is(err, localAuthz.ErrForbidden) {
			t.Errorf("party-gated Authorize after the parent's revocation = %v, want ErrForbidden", err)
		}
		if got := listed(t); got[okRow] || got[noRow] {
			t.Errorf("the list after the parent's revocation = %v, want neither party row", got)
		}
	})
}

// ---------------------------------------------------------------------------
// 10. Open redirect
// ---------------------------------------------------------------------------

func TestSecurityMatrix_OpenRedirect(t *testing.T) {
	single := env.seedClient(t, false)
	multi := env.seedClient(t, false, "https://one."+uniq("m")+".example.test", "http://multi.localhost:5173")
	other := env.seedClient(t, false)
	allowed := func(slug, origin string) bool {
		switch slug {
		case single.slug:
			return origin == single.origin
		case multi.slug:
			rows, err := env.pool.Query(context.Background(),
				`SELECT o.origin FROM mod_users.app_client_origins o JOIN public.apps a ON a.id = o.app_id WHERE a.slug = $1`, slug)
			if err != nil {
				t.Fatalf("list origins: %v", err)
			}
			list, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatalf("collect origins: %v", err)
			}
			for _, o := range list {
				if o == origin {
					return true
				}
			}
		}
		return false
	}

	evil := "https://evil.example.test"
	userinfo := strings.Replace(single.origin, "https://", "https://"+"evil.example.test@", 1)
	vectors := []struct {
		name string
		slug string
		set  func(b map[string]any)
	}{
		{"unregistered origin", single.slug, func(b map[string]any) { b["redirect_origin"] = evil }},
		{"another app's registered origin", single.slug, func(b map[string]any) { b["redirect_origin"] = other.origin }},
		{"registered origin with a path", single.slug, func(b map[string]any) { b["redirect_origin"] = single.origin + "/steal" }},
		{"registered origin with userinfo", single.slug, func(b map[string]any) { b["redirect_origin"] = userinfo }},
		{"registered origin as a prefix of another host", single.slug, func(b map[string]any) { b["redirect_origin"] = single.origin + ".evil.example.test" }},
		{"registered origin downgraded to http", single.slug, func(b map[string]any) {
			b["redirect_origin"] = "http://" + strings.TrimPrefix(single.origin, "https://")
		}},
		{"protocol-relative", single.slug, func(b map[string]any) { b["redirect_origin"] = "//evil.example.test" }},
		{"null origin", single.slug, func(b map[string]any) { b["redirect_origin"] = "null" }},
		{"javascript scheme", single.slug, func(b map[string]any) { b["redirect_origin"] = "javascript:alert(1)" }},
		{"upper-cased registered origin", single.slug, func(b map[string]any) { b["redirect_origin"] = strings.ToUpper(single.origin) }},
		{"multi-origin app, unregistered origin", multi.slug, func(b map[string]any) { b["redirect_origin"] = evil }},
		{"multi-origin app, no origin named", multi.slug, func(b map[string]any) {}},
		{"multi-origin app, another app's origin", multi.slug, func(b map[string]any) { b["redirect_origin"] = single.origin }},
		{"state that looks like a redirect", single.slug, func(b map[string]any) { b["state"] = evil + "/cb&redirect_url=" + evil }},
		{"redirect_url field in the body", single.slug, func(b map[string]any) { b["redirect_url"] = evil + "/cb"; b["redirect_uri"] = evil }},
		{"client_id padded with an origin", single.slug + "@" + evil, func(b map[string]any) {}},
	}
	// An app with several origins and none named has no acceptable redirect
	// origin: the answer is a refusal, never one of the registered origins.
	refuse := map[string]bool{"multi-origin app, no origin named": true}
	headers := map[string]string{
		"Sec-Fetch-Site": "same-origin", "Origin": evil, "Referer": evil + "/page",
		"Host": "evil.example.test", "X-Forwarded-Host": "evil.example.test", "X-Forwarded-Proto": "http",
	}

	for _, v := range vectors {
		v := v
		t.Run(v.name, func(t *testing.T) {
			// A host session of its own: the authorize limit counts per session.
			host := env.register(t).tk
			body := authorizeReq(v.slug, "s")
			v.set(body)
			for name, hdr := range map[string]map[string]string{"plain": sameOrigin, "hostile headers": headers} {
				r := env.hostCall(t, "/v1/session/authorize", host.access(), body, hdr)
				if refuse[v.name] && r.status == http.StatusOK {
					t.Errorf("%s %s: accepted, want a refusal naming redirect_origin", v.name, name)
					continue
				}
				if refuse[v.name] && !strings.Contains(string(r.raw), "redirect_origin") {
					t.Errorf("%s %s: refusal %s does not name redirect_origin", v.name, name, r.raw)
				}
				if r.status != http.StatusOK {
					r.wantNoTokens(t, v.name+" "+name)
					if strings.Contains(string(r.raw), "evil") {
						t.Errorf("%s %s: the refusal reflects the hostile value: %s", v.name, name, r.raw)
					}
					continue
				}
				origin, _, _ := r.redirect(t)
				if !allowed(v.slug, origin) {
					t.Errorf("%s %s: redirected to %q, outside the app's registered origins", v.name, name, origin)
				}
			}
		})
	}

	t.Run("a well-formed request redirects only to the registered origin whatever the headers carry", func(t *testing.T) {
		host := env.register(t).tk
		b := authorizeReq(single.slug, "s")
		origin, code, _ := env.hostCall(t, "/v1/session/authorize", host.access(), b, headers).redirect(t)
		if origin != single.origin || code == "" {
			t.Errorf("redirect origin %q code %q, want %q", origin, code, single.origin)
		}
	})
}

// setLoginMaxAuthAge sets the login operation's max_auth_age and reloads the
// engine's operation registry, restoring the original value when the test
// ends.
func (s *stack) setLoginMaxAuthAge(t *testing.T, maxAuthAge string) {
	t.Helper()
	ctx := context.Background()
	var orig *string
	if err := s.pool.QueryRow(ctx,
		`SELECT max_auth_age::text FROM authz_operations WHERE slug = 'login'`).Scan(&orig); err != nil {
		t.Fatalf("read login policy: %v", err)
	}
	apply := func(age *string) {
		if _, err := s.pool.Exec(ctx,
			`UPDATE authz_operations SET max_auth_age = $1::interval WHERE slug = 'login'`, age); err != nil {
			t.Fatalf("set login policy: %v", err)
		}
		if err := s.opReg.Reload(ctx, authzdb.New(s.pool)); err != nil {
			t.Fatalf("reload operation registry: %v", err)
		}
	}
	t.Cleanup(func() { apply(orig) })
	apply(&maxAuthAge)
}
