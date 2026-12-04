//go:build integration

package integration

// Delegation: POST /v1/session/authorize delegates a host session to a
// registered client app as a delegated child session, the code is redeemed at
// POST /v1/auth/handoff, and the child lives and dies with its parent.

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/moduleforge/mod-users/api/internal/auth"
	svc "github.com/moduleforge/mod-users/api/internal/service"
)

// client is a registered client app.
type client struct {
	slug   string
	id     int64
	origin string
}

// seedClient seeds an app and registers origins for it through the
// client-origin registry (the first origin is client.origin; none when
// noOrigin).
func (s *stack) seedClient(t *testing.T, inviteOnly bool, origins ...string) client {
	t.Helper()
	slug := uniq("client-")
	id := s.seedApp(t, slug, inviteOnly)
	if len(origins) == 0 {
		origins = []string{"https://" + slug + ".example.test"}
	}
	s.registerOrigins(t, slug, origins...)
	c := client{slug: slug, id: id}
	if origins[0] != "" {
		c.origin = origins[0]
	}
	return c
}

// registerOrigins registers origins for the app (an empty string registers
// nothing).
func (s *stack) registerOrigins(t *testing.T, slug string, origins ...string) {
	t.Helper()
	reg := svc.NewAppClientOriginService()
	err := pgx.BeginFunc(context.Background(), s.pool, func(tx pgx.Tx) error {
		for _, o := range origins {
			if o == "" {
				continue
			}
			if _, err := reg.RegisterOriginInTx(context.Background(), tx, slug, o); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("register origins: %v", err)
	}
}

// authorizeReq is an authorize body for the client with the shared verifier's
// challenge.
func authorizeReq(slug, state string) map[string]any {
	return map[string]any{
		"client_id": slug, "code_challenge": auth.HandoffChallenge(handoffVerifier),
		"code_challenge_method": "S256", "state": state,
	}
}

// authorize posts an authorize call as the host GUI does: same-origin, JSON,
// with the bearer token.
func (s *stack) authorize(t *testing.T, token string, body map[string]any) *resp {
	t.Helper()
	return s.hostCall(t, "/v1/session/authorize", token, body, sameOrigin)
}

// redirect decodes a 200 authorize answer into its origin and the code and
// state of its fragment.
func (r *resp) redirect(t *testing.T) (origin, code, state string) {
	t.Helper()
	r.wantStatus(t, http.StatusOK)
	var body struct {
		RedirectURL string `json:"redirect_url"`
	}
	r.into(t, &body)
	u, err := url.Parse(body.RedirectURL)
	if err != nil {
		t.Fatalf("redirect_url %q: %v", body.RedirectURL, err)
	}
	if u.Path != "/auth/callback" || u.RawQuery != "" {
		t.Fatalf("redirect_url %q: want <origin>/auth/callback#...", body.RedirectURL)
	}
	frag, err := url.ParseQuery(u.EscapedFragment())
	if err != nil {
		t.Fatalf("fragment of %q: %v", body.RedirectURL, err)
	}
	return u.Scheme + "://" + u.Host, frag.Get("code"), frag.Get("state")
}

// delegate authorizes the client from token and redeems the code.
func (s *stack) delegate(t *testing.T, token string, c client) tokens {
	t.Helper()
	_, code, _ := s.authorize(t, token, authorizeReq(c.slug, "st")).redirect(t)
	return s.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).wantStatus(t, http.StatusOK).tok(t)
}

// grantLogin grants login on the app to a profile.
func (s *stack) grantLogin(t *testing.T, profileID, appID int64) {
	t.Helper()
	s.exec(t, "login grant", `INSERT INTO grants (actor_id, operation_id, target_id, granted_by) VALUES ($1, $2, $3, NULL)`,
		profileID, s.opID(t, "login"), appID)
}

// childOf returns the live child session of the parent for the app.
func (s *stack) childRows(t *testing.T, parentUUID string, appID int64) int64 {
	t.Helper()
	return s.scanInt64(t, "child rows", `
SELECT count(*) FROM mod_users.sessions c JOIN mod_users.sessions p ON p.id = c.parent_session_id
 WHERE p.uuid = $1::uuid AND c.app_id = $2`, parentUUID, appID)
}

func (s *stack) revokeReason(t *testing.T, sessionUUID string) string {
	t.Helper()
	var reason *string
	if err := s.pool.QueryRow(context.Background(),
		`SELECT revoke_reason FROM mod_users.sessions WHERE uuid = $1::uuid`, sessionUUID).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	if reason == nil {
		return ""
	}
	return *reason
}

// loginObservationsOf counts the `login` `session` observations of a session.
func (s *stack) loginObservationsOf(sessionUUID string) (n int, parent string) {
	for _, o := range s.obs.all() {
		if o.Op != "login" || o.Resource != "session" {
			continue
		}
		if m, ok := o.After.(map[string]any); ok && m["uuid"] == sessionUUID {
			n++
			if p, ok := m["parent_session_uuid"].(string); ok {
				parent = p
			}
		}
	}
	return n, parent
}

func TestDelegation_CreatesAndReusesTheChild(t *testing.T) {
	c := env.seedClient(t, false)
	a := env.register(t)
	host := a.tk
	parent := env.sessionRow(t, host.Session.UUID)

	r := env.authorize(t, host.access(), authorizeReq(c.slug, "s t&ate/é"))
	if cc := r.header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	origin, code, state := r.redirect(t)
	if origin != c.origin || state != "s t&ate/é" || code == "" {
		t.Fatalf("redirect origin %q state %q code %q", origin, state, code)
	}

	var (
		childUUID                     string
		authTime, expires             time.Time
		acr                           int16
		amr                           []string
		pPrincipal, cPrincipal, appID int64
	)
	if err := env.pool.QueryRow(context.Background(), `
SELECT c.uuid::text, c.auth_time, c.expires_at, c.acr, c.amr, c.principal_id, p.principal_id, c.app_id
  FROM mod_users.sessions c JOIN mod_users.sessions p ON p.id = c.parent_session_id
 WHERE p.id = $1`, parent.ID).Scan(&childUUID, &authTime, &expires, &acr, &amr, &cPrincipal, &pPrincipal, &appID); err != nil {
		t.Fatalf("read child: %v", err)
	}
	if !authTime.Equal(parent.AuthTime.Time) || !expires.Equal(parent.ExpiresAt.Time) || acr != parent.Acr ||
		strings.Join(amr, ",") != strings.Join(parent.Amr, ",") || cPrincipal != pPrincipal || appID != c.id {
		t.Errorf("child auth_time %v expires %v acr %d amr %v principal %d app %d; parent %v %v %d %v %d app %d",
			authTime, expires, acr, amr, cPrincipal, appID, parent.AuthTime.Time, parent.ExpiresAt.Time, parent.Acr, parent.Amr, pPrincipal, c.id)
	}
	// The factors are copies: same credentials, asserted_acr and verified_at.
	if diff := env.scanInt64(t, "factor diff", `
SELECT count(*) FROM (
  (SELECT credential_id, asserted_acr, verified_at FROM mod_users.session_factors WHERE session_id = $1
   EXCEPT SELECT credential_id, asserted_acr, verified_at FROM mod_users.session_factors WHERE session_id = $2)
  UNION ALL
  (SELECT credential_id, asserted_acr, verified_at FROM mod_users.session_factors WHERE session_id = $2
   EXCEPT SELECT credential_id, asserted_acr, verified_at FROM mod_users.session_factors WHERE session_id = $1)) d`,
		parent.ID, env.sessionID(t, childUUID)); diff != 0 {
		t.Errorf("child factors differ from the parent's in %d rows", diff)
	}
	if n, p := env.loginObservationsOf(childUUID); n != 1 || p != host.Session.UUID {
		t.Errorf("login observations of the child = %d (parent %q), want 1 naming %s", n, p, host.Session.UUID)
	}

	// Redemption: aud is the app slug, sid the child, with a refresh lineage.
	tk := env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).wantStatus(t, http.StatusOK).tok(t)
	claims := claimsOf(t, tk.access())
	if !audContains(claims["aud"], c.slug) || claims["sid"] != childUUID {
		t.Fatalf("child token aud %v sid %v, want %s and %s", claims["aud"], claims["sid"], c.slug, childUUID)
	}
	if tk.RefreshToken == nil || tk.Session == nil || tk.Session.UUID != childUUID {
		t.Fatalf("redemption response = %s", "no refresh token or wrong session")
	}
	env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(tk)).wantStatus(t, http.StatusOK)

	// A second open reuses the live child and observes nothing new.
	_, code2, _ := env.authorize(t, host.access(), authorizeReq(c.slug, "again")).redirect(t)
	if n := env.childRows(t, host.Session.UUID, c.id); n != 1 {
		t.Fatalf("children after a second open = %d, want 1", n)
	}
	if n, _ := env.loginObservationsOf(childUUID); n != 1 {
		t.Errorf("login observations after reuse = %d, want 1", n)
	}
	tk2 := env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code2)).wantStatus(t, http.StatusOK).tok(t)
	if claimsOf(t, tk2.access())["sid"] != childUUID {
		t.Error("the reused child's code carried another session")
	}

	// Fork and switch of the child keep the client app's audience.
	fk := env.do(t, http.MethodPost, "/v1/session/fork", tk.access(), nil).wantStatus(t, http.StatusOK).tok(t)
	if fc := claimsOf(t, fk.access()); !audContains(fc["aud"], c.slug) || fc["sid"] != childUUID {
		t.Errorf("forked child token aud %v sid %v", fc["aud"], fc["sid"])
	}
	sw := env.do(t, http.MethodPost, "/v1/session/switch", tk.access(), map[string]string{"profile_uuid": tk.Profile.UUID}).
		wantStatus(t, http.StatusOK).tok(t)
	if sc := claimsOf(t, sw.access()); !audContains(sc["aud"], c.slug) || sc["sid"] != childUUID {
		t.Errorf("switched child token aud %v sid %v", sc["aud"], sc["sid"])
	}
}

func TestDelegation_CodeIsSingleUseShortLivedAndPKCEBound(t *testing.T) {
	c := env.seedClient(t, false)
	host := env.register(t).tk

	// Replay.
	_, code, _ := env.authorize(t, host.access(), authorizeReq(c.slug, "s")).redirect(t)
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).wantStatus(t, http.StatusOK)
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).
		wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")

	// Expiry: 60 seconds.
	_, code, _ = env.authorize(t, host.access(), authorizeReq(c.slug, "s")).redirect(t)
	var ttl time.Duration
	if err := env.pool.QueryRow(context.Background(), `
SELECT expires_at - created_at FROM mod_users.auth_challenges WHERE code_hash = $1`, svc.HashToken(code)).Scan(&ttl); err != nil {
		t.Fatal(err)
	}
	if ttl < 59*time.Second || ttl > 61*time.Second {
		t.Errorf("code lifetime = %v, want 60s", ttl)
	}
	env.exec(t, "expire code", `UPDATE mod_users.auth_challenges SET expires_at = now() - interval '1 second' WHERE code_hash = $1`, svc.HashToken(code))
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).
		wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")

	// A PKCE mismatch is refused and spends the code (one verifier attempt).
	_, code, _ = env.authorize(t, host.access(), authorizeReq(c.slug, "s")).redirect(t)
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", map[string]string{"code": code, "verifier": strings.Repeat("a", 43)}).
		wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).
		wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")

	// A missing verifier is a 400 and leaves the code usable.
	_, code, _ = env.authorize(t, host.access(), authorizeReq(c.slug, "s")).redirect(t)
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", map[string]string{"code": code}).wantStatus(t, http.StatusBadRequest)
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).wantStatus(t, http.StatusOK)

	// The code is bound to the challenge the request named, not to any other.
	other := authorizeReq(c.slug, "s")
	other["code_challenge"] = auth.HandoffChallenge(strings.Repeat("b", 43))
	_, code, _ = env.authorize(t, host.access(), other).redirect(t)
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).
		wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
}

func TestDelegation_LoginGateAtDelegationAndRedemption(t *testing.T) {
	c := env.seedClient(t, true)
	a := env.register(t)
	host := a.tk
	personal := env.personalProfileID(t, env.principalID(t, a.Email))

	// No grant: refused, and no child row is left behind.
	env.authorize(t, host.access(), authorizeReq(c.slug, "s")).
		wantError(t, http.StatusForbidden, "forbidden", "users.app_login_not_granted")
	if n := env.childRows(t, host.Session.UUID, c.id); n != 0 {
		t.Fatalf("a refused delegation left %d child rows", n)
	}

	// With the grant: delegated and redeemed, acting as the granted profile.
	env.grantLogin(t, personal, c.id)
	tk := env.delegate(t, host.access(), c)
	if tk.Profile == nil || tk.Profile.UUID != env.profileUUID(t, personal) {
		t.Fatalf("child token acts as %+v, want the personal profile", tk.Profile)
	}

	// The gate re-runs at redemption: a grant removed between authorize and
	// redemption refuses the code.
	_, code, _ := env.authorize(t, host.access(), authorizeReq(c.slug, "s")).redirect(t)
	env.exec(t, "remove grant", `DELETE FROM grants WHERE actor_id = $1 AND target_id = $2`, personal, c.id)
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).
		wantError(t, http.StatusUnauthorized, "users.profile_unavailable", "app_login_not_granted")
	// And on the child's next request (the per-request gate).
	env.do(t, http.MethodGet, "/v1/session", tk.access(), nil).
		wantError(t, http.StatusUnauthorized, "users.profile_unavailable", "app_login_not_granted")
}

func TestDelegation_OnlyAHostSessionCanAuthorize(t *testing.T) {
	c := env.seedClient(t, false)
	other := env.seedClient(t, false)
	a := env.register(t)
	host := a.tk

	// A delegated child cannot authorize, for another app or its own.
	child := env.delegate(t, host.access(), c)
	for _, slug := range []string{other.slug, c.slug} {
		env.authorize(t, child.access(), authorizeReq(slug, "s")).
			wantError(t, http.StatusForbidden, "forbidden", "users.delegation_not_allowed")
	}
	// A client-audience session is always a delegated child (a direct sign-in
	// naming a client app is refused); a third app's child cannot authorize
	// for the other app either.
	third := env.seedClient(t, false)
	thirdChild := env.delegate(t, host.access(), third)
	env.authorize(t, thirdChild.access(), authorizeReq(other.slug, "s")).
		wantError(t, http.StatusForbidden, "forbidden", "users.delegation_not_allowed")

	// An impersonation cannot authorize.
	party := env.seedParty(t, "Deleg Imp "+uniq("p"))
	admin := env.newImpAdmin(t, party)
	m := env.newMember(t, party)
	imp := env.startImp(t, admin.tok.access(), m.profUUID, "support").wantStatus(t, http.StatusCreated).tok(t)
	env.authorize(t, imp.access(), authorizeReq(c.slug, "s")).
		wantError(t, http.StatusForbidden, "forbidden", "users.delegation_not_allowed")

	// A revoked host session cannot authorize.
	env.do(t, http.MethodPost, "/v1/session/logout", host.access(), nil).wantStatus(t, http.StatusNoContent)
	env.authorize(t, host.access(), authorizeReq(other.slug, "s")).wantError(t, http.StatusUnauthorized, "unauthenticated", "")

	if n := env.scanInt64(t, "children of refused sources", `
SELECT count(*) FROM mod_users.sessions WHERE app_id = $1 AND parent_session_id IS NOT NULL`, other.id); n != 0 {
		t.Errorf("refused sources created %d children of the other app", n)
	}
}

func TestDelegation_UnregisteredClientsAnswerIdentically(t *testing.T) {
	host := env.register(t).tk

	archived := env.seedClient(t, false)
	env.exec(t, "archive", `UPDATE entities SET archived_at = now() WHERE id = $1`, archived.id)
	noOrigin := env.seedClient(t, false, "")
	registered := env.seedClient(t, false)

	var bodies []string
	for name, body := range map[string]map[string]any{
		"unknown app":             authorizeReq("no-such-"+uniq("app"), "s"),
		"archived app":            authorizeReq(archived.slug, "s"),
		"app with no origin":      authorizeReq(noOrigin.slug, "s"),
		"the host's own audience": authorizeReq("mod-users", "s"),
		"unregistered origin": func() map[string]any {
			b := authorizeReq(registered.slug, "s")
			b["redirect_origin"] = "https://evil.example.test"
			return b
		}(),
	} {
		r := env.authorize(t, host.access(), body)
		r.wantError(t, http.StatusForbidden, "forbidden", "users.client_not_registered")
		if strings.Contains(string(r.raw), "redirect_url") || strings.Contains(string(r.raw), "evil") {
			t.Errorf("%s: body leaks %s", name, r.raw)
		}
		bodies = append(bodies, string(r.raw))
	}
	for _, b := range bodies[1:] {
		if b != bodies[0] {
			t.Errorf("refusal bodies differ: %s vs %s", b, bodies[0])
		}
	}
	if n := env.scanInt64(t, "children", `SELECT count(*) FROM mod_users.sessions WHERE app_id = ANY($1)`,
		[]int64{archived.id, noOrigin.id, registered.id}); n != 0 {
		t.Errorf("refused delegations created %d sessions", n)
	}

	// Several origins: one must be named, and only a registered one is used.
	multi := env.seedClient(t, false, "https://one."+uniq("m")+".example.test", "http://multi.localhost:5173")
	env.authorize(t, host.access(), authorizeReq(multi.slug, "s")).
		wantError(t, http.StatusBadRequest, "invalid_input", "users.redirect_origin_required")
	b := authorizeReq(multi.slug, "s")
	b["redirect_origin"] = "http://multi.localhost:5173"
	if origin, _, _ := env.authorize(t, host.access(), b).redirect(t); origin != "http://multi.localhost:5173" {
		t.Errorf("redirect origin = %q", origin)
	}
}

func TestDelegation_HostLogoutCascadesAndChildLogoutDoesNot(t *testing.T) {
	ca := env.seedClient(t, false)
	cb := env.seedClient(t, false)
	a := env.register(t)
	host := env.login(t, a)

	childA := env.delegate(t, host.access(), ca)
	childB := env.delegate(t, host.access(), cb)

	// In-app logout ends that child only.
	env.do(t, http.MethodPost, "/v1/session/logout", childA.access(), nil).wantStatus(t, http.StatusNoContent)
	if got := env.revokeReason(t, childA.Session.UUID); got != "logout" {
		t.Errorf("child A revoke_reason = %q, want logout", got)
	}
	if status, _ := env.probe(t, "/v1/probe", host.access()); status != http.StatusOK {
		t.Fatalf("parent after a child logout = %d, want live", status)
	}
	if r := env.do(t, http.MethodGet, "/v1/session", childB.access(), nil); r.status != http.StatusOK {
		t.Fatalf("sibling after a child logout = %d, want live", r.status)
	}
	// Re-opening the app delegates a fresh child.
	childA2 := env.delegate(t, host.access(), ca)
	if childA2.Session.UUID == childA.Session.UUID {
		t.Fatal("a logged-out child was reused")
	}

	// Host logout ends the host session and every child.
	env.do(t, http.MethodPost, "/v1/session/logout", host.access(), nil).wantStatus(t, http.StatusNoContent)
	for _, ch := range []tokens{childB, childA2} {
		if got := env.revokeReason(t, ch.Session.UUID); got != "parent_revoked" {
			t.Errorf("child revoke_reason = %q, want parent_revoked", got)
		}
		env.do(t, http.MethodGet, "/v1/session", ch.access(), nil).wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
		env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(ch)).wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
	}
	if got := env.revokeReason(t, childA.Session.UUID); got != "logout" {
		t.Errorf("an already revoked child was revoked again: %q", got)
	}
}

func TestDelegation_ADeadParentMakesTheChildDead(t *testing.T) {
	c := env.seedClient(t, false)
	a := env.register(t)
	host := env.login(t, a)
	child := env.delegate(t, host.access(), c)
	_, pending, _ := env.authorize(t, host.access(), authorizeReq(c.slug, "s")).redirect(t)

	// End the parent without the cascade (as an expiry does): every session
	// route, refresh and redemption treats the child as dead.
	env.exec(t, "expire parent", `UPDATE mod_users.sessions SET expires_at = now() - interval '1 second' WHERE uuid = $1::uuid`, host.Session.UUID)
	if got := env.revokeReason(t, child.Session.UUID); got != "" {
		t.Fatalf("the child was revoked (%q); the test needs it unrevoked", got)
	}
	env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(child)).wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(pending)).wantError(t, http.StatusUnauthorized, "users.session_revoked", "")

	// The service's own liveness, behind the authenticator.
	childID := env.sessionID(t, child.Session.UUID)
	profile := mustUUID(t, child.Profile.UUID)
	ctx := context.Background()
	if _, err := env.sessions.Current(ctx, childID, profile); !errorsIs(err, svc.ErrSessionRevoked) {
		t.Errorf("Current = %v, want ErrSessionRevoked", err)
	}
	if _, err := env.sessions.Fork(ctx, childID, profile); !errorsIs(err, svc.ErrSessionRevoked) {
		t.Errorf("Fork = %v, want ErrSessionRevoked", err)
	}
	if _, err := env.sessions.Switch(ctx, childID, profile); !errorsIs(err, svc.ErrSessionRevoked) {
		t.Errorf("Switch = %v, want ErrSessionRevoked", err)
	}
	if _, err := env.sessions.StepUpPassword(ctx, childID, profile, a.Password); !errorsIs(err, svc.ErrSessionRevoked) {
		t.Errorf("StepUpPassword = %v, want ErrSessionRevoked", err)
	}
}

func TestDelegation_CredentialRevocationAndPrincipalDisableEndTheChildren(t *testing.T) {
	c := env.seedClient(t, false)

	t.Run("credential revocation", func(t *testing.T) {
		a := env.register(t)
		env.verifyRegisteredEmail(t, a)
		host := env.login(t, a)
		child := env.delegate(t, host.access(), c)
		pw := env.credentialUUID(t, host.access(), "password")
		env.do(t, http.MethodDelete, "/v1/me/credentials/"+pw, host.access(), nil).wantStatus(t, http.StatusNoContent)
		env.do(t, http.MethodGet, "/v1/session", child.access(), nil).wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
		if got := env.revokeReason(t, child.Session.UUID); got == "" {
			t.Error("the child is unrevoked after its factor credential was revoked")
		}
	})

	t.Run("principal disable", func(t *testing.T) {
		admin := env.register(t)
		opTok, _ := env.makeOperator(t, admin)
		victim := env.register(t)
		host := env.login(t, victim)
		child := env.delegate(t, host.access(), c)
		vUUID := env.entityUUID(t, env.principalID(t, victim.Email))
		env.do(t, http.MethodPost, "/v1/principals/"+vUUID+"/disable", opTok.access(), map[string]string{"reason": "test"}).
			wantStatus(t, http.StatusOK)
		if r := env.do(t, http.MethodGet, "/v1/session", child.access(), nil); r.status != http.StatusUnauthorized {
			t.Fatalf("child of a disabled principal: %d", r.status)
		}
		if got := env.revokeReason(t, child.Session.UUID); got == "" {
			t.Error("the child is unrevoked after its principal was disabled")
		}
	})
}

func TestDelegation_AuthorizeIsRateLimitedPerHostSession(t *testing.T) {
	c := env.seedClient(t, false)
	host := env.register(t).tk
	other := env.register(t).tk
	limit := svc.SessionConfigFrom(env.cfg).AuthorizeRateLimit
	if limit <= 0 {
		limit = 30 // config.DefaultAuthorizeRateLimit
	}
	// Refused calls count too.
	for i := 0; i < limit; i++ {
		env.authorize(t, host.access(), authorizeReq("no-such-"+uniq("app"), "s")).wantStatus(t, http.StatusForbidden)
	}
	limited := env.authorize(t, host.access(), authorizeReq(c.slug, "s"))
	limited.wantError(t, http.StatusTooManyRequests, "rate_limited", "")
	if secs, err := strconv.Atoi(limited.header.Get("Retry-After")); err != nil || secs < 1 || secs > 60 {
		t.Fatalf("Retry-After = %q, want integer seconds in [1, 60]", limited.header.Get("Retry-After"))
	}
	// Another host session keeps its own budget.
	env.authorize(t, other.access(), authorizeReq(c.slug, "s")).wantStatus(t, http.StatusOK)
}

func TestDelegation_OriginRegistry(t *testing.T) {
	slug := uniq("reg-")
	appID := env.seedApp(t, slug, false)
	reg := svc.NewAppClientOriginService()
	ctx := context.Background()
	err := pgx.BeginFunc(ctx, env.pool, func(tx pgx.Tx) error {
		got, err := reg.RegisterOriginInTx(ctx, tx, slug, " HTTPS://App.Example.TEST/ ")
		if err != nil {
			return err
		}
		if got.Origin != "https://app.example.test" || got.AppID != appID {
			t.Errorf("registered %+v", got)
		}
		// A repeat is a no-op and leaves the transaction usable.
		if _, err := reg.RegisterOriginInTx(ctx, tx, slug, "https://app.example.test"); err != nil {
			return err
		}
		for _, bad := range []string{"http://app.example.test", "https://app.example.test/cb", "https://*.example.test"} {
			if _, err := reg.RegisterOriginInTx(ctx, tx, slug, bad); !errorsIs(err, svc.ErrClientOriginInvalid) {
				t.Errorf("register %q = %v, want ErrClientOriginInvalid", bad, err)
			}
		}
		if _, err := reg.RegisterOriginInTx(ctx, tx, "no-such-app", "https://x.example.test"); !errorsIs(err, svc.ErrClientAppUnknown) {
			t.Errorf("unknown app = %v", err)
		}
		list, err := reg.ListOriginsInTx(ctx, tx, slug)
		if err != nil {
			return err
		}
		if len(list) != 1 || list[0].Origin != "https://app.example.test" || list[0].AppSlug != slug {
			t.Errorf("list = %+v", list)
		}
		removed, err := reg.RemoveOriginInTx(ctx, tx, slug, "https://app.example.test")
		if err != nil || !removed {
			t.Errorf("remove = %v, %v", removed, err)
		}
		removed, err = reg.RemoveOriginInTx(ctx, tx, slug, "https://app.example.test")
		if err != nil || removed {
			t.Errorf("second remove = %v, %v", removed, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("registry transaction: %v", err)
	}
}
