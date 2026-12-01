//go:build integration

package integration

// Audience gates at the host: a registered client app's token authenticates
// on the session routes only, acting on its own session; the
// client-credentials audience gate at mint time and on every request.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/moduleforge/mod-users/api/internal/auth"
)

// A delegated child's token (aud = the client app) works on the session
// routes, acting on its own session only, and is refused everywhere else.
func TestAudienceGates_ClientTokenOnSessionRoutesOnly(t *testing.T) {
	c := env.seedClient(t, false)
	a := env.register(t)
	host := env.login(t, a)
	child := env.delegate(t, host.access(), c)

	// GET /v1/session describes the child, not the host session.
	var cur struct {
		Session struct {
			UUID string `json:"uuid"`
		} `json:"session"`
	}
	env.do(t, http.MethodGet, "/v1/session", child.access(), nil).wantStatus(t, http.StatusOK).into(t, &cur)
	if cur.Session.UUID != child.Session.UUID {
		t.Fatalf("GET /v1/session with a client token = session %s, want the child %s", cur.Session.UUID, child.Session.UUID)
	}

	// Switch and fork yield tokens for the child, with the client's audience.
	for name, r := range map[string]*resp{
		"switch": env.do(t, http.MethodPost, "/v1/session/switch", child.access(), map[string]string{"profile_uuid": child.Profile.UUID}),
		"fork":   env.do(t, http.MethodPost, "/v1/session/fork", child.access(), nil),
	} {
		tk := r.wantStatus(t, http.StatusOK).tok(t)
		if cl := claimsOf(t, tk.access()); !audContains(cl["aud"], c.slug) || cl["sid"] != child.Session.UUID {
			t.Errorf("%s: aud %v sid %v, want %s and the child %s", name, cl["aud"], cl["sid"], c.slug, child.Session.UUID)
		}
	}

	// Every other route refuses the client audience, whatever the session.
	env.do(t, http.MethodGet, "/v1/me", child.access(), nil).wantError(t, http.StatusUnauthorized, "unauthorized", "")
	env.do(t, http.MethodGet, "/v1/principals", child.access(), nil).wantError(t, http.StatusUnauthorized, "unauthorized", "")
	env.do(t, http.MethodGet, "/v1/probe", child.access(), nil).wantError(t, http.StatusUnauthorized, "unauthorized", "")
	// Authorize is on the session prefix but refuses a client audience.
	env.authorize(t, child.access(), authorizeReq(c.slug, "s")).
		wantError(t, http.StatusForbidden, "forbidden", "users.delegation_not_allowed")

	// Logout ends the child only; the host session and its routes stay live.
	env.do(t, http.MethodPost, "/v1/session/logout", child.access(), nil).wantStatus(t, http.StatusNoContent)
	if got := env.revokeReason(t, child.Session.UUID); got != "logout" {
		t.Errorf("child revoke_reason = %q, want logout", got)
	}
	if got := env.revokeReason(t, host.Session.UUID); got != "" {
		t.Errorf("the host session was revoked (%q) by the child's logout", got)
	}
	env.do(t, http.MethodGet, "/v1/me", host.access(), nil).wantStatus(t, http.StatusOK)
	env.do(t, http.MethodGet, "/v1/session", child.access(), nil).wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
}

// The client audience is refused outside the session routes even when the
// host pins AUTH_ACCEPTED_AUDIENCES, and accepted on them in addition to the
// pinned list; a pinned list naming the client does not open other routes.
func TestAudienceGates_PinnedAcceptedAudiences(t *testing.T) {
	c := env.seedClient(t, false)
	a := env.register(t)
	host := env.login(t, a)
	child := env.delegate(t, host.access(), c)

	verifier, err := auth.NewLocalVerifier(context.Background(), env.cfg.LocalAuth)
	if err != nil {
		t.Fatalf("verifier: %v", err)
	}
	req := func(tok string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		return r
	}
	for _, accepted := range [][]string{{env.cfg.Auth.DefaultAudience}, {env.cfg.Auth.DefaultAudience, c.slug}} {
		cfg := env.cfg.Auth
		cfg.AcceptedAudiences = accepted
		authn := auth.NewAuthenticator(env.pool, verifier, cfg)
		authn.SetAppGate(env.az)

		if _, err := authn.Authenticate(req(child.access())); !errorsIs(err, auth.ErrInvalidToken) {
			t.Errorf("pinned %v: client token on another route: err = %v, want ErrInvalidToken", accepted, err)
		}
		id, err := authn.AuthenticateSessionRoute(req(child.access()))
		if err != nil || !id.ClientAudience || id.SessionUUID.String() != child.Session.UUID {
			t.Errorf("pinned %v: client token on a session route: id %+v err %v", accepted, id, err)
		}
		hostID, err := authn.Authenticate(req(host.access()))
		if err != nil || hostID.ClientAudience {
			t.Errorf("pinned %v: host token: id %+v err %v", accepted, hostID, err)
		}
	}
}

// Client-credentials audience gate: minting a token for an invite-only app
// needs the `login` grant for the API key's profile, and removing the grant
// refuses the token's next request.
func TestAudienceGates_ClientCredentialsGate(t *testing.T) {
	sa := env.seedServiceAccount(t)
	slug := uniq("peer-")
	appID := env.seedApp(t, slug, true)
	body := clientCredentials(sa)
	body["app"] = slug

	// No grant: refused at mint time, in the token endpoint's error shape.
	env.do(t, http.MethodPost, "/v1/auth/token", "", body).
		wantError(t, http.StatusForbidden, "users.app_login_not_granted", "")

	// With the grant: issued with the app's audience and usable.
	env.grantLogin(t, sa.ProfileID, appID)
	tk := env.do(t, http.MethodPost, "/v1/auth/token", "", body).wantStatus(t, http.StatusOK).tok(t)
	if cl := claimsOf(t, tk.access()); !audContains(cl["aud"], slug) {
		t.Fatalf("aud = %v, want %s", cl["aud"], slug)
	}
	if status, p := env.probe(t, "/v1/probe", tk.access()); status != http.StatusOK || p.CredentialID == 0 {
		t.Fatalf("probe with the granted cid token = %d %+v", status, p)
	}

	// The grant removed: the next request is refused by the per-request gate.
	env.exec(t, "remove grant", `DELETE FROM grants WHERE actor_id = $1 AND target_id = $2`, sa.ProfileID, appID)
	env.do(t, http.MethodGet, "/v1/probe", tk.access(), nil).
		wantError(t, http.StatusUnauthorized, "users.profile_unavailable", "app_login_not_granted")

	// A request naming no app keeps the default audience and no gate.
	plain := env.do(t, http.MethodPost, "/v1/auth/token", "", clientCredentials(sa)).wantStatus(t, http.StatusOK).tok(t)
	if cl := claimsOf(t, plain.access()); !audContains(cl["aud"], env.cfg.Auth.DefaultAudience) {
		t.Errorf("aud = %v, want the default audience", cl["aud"])
	}
	if status, _ := env.probe(t, "/v1/probe", plain.access()); status != http.StatusOK {
		t.Errorf("default-audience cid token = %d, want 200", status)
	}
}
