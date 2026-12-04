//go:build integration

package integration

// The profile a delegated child's token acts as: the profile the child was
// gated and observed as at authorize, bound to the code and landed on at
// redemption, or the redemption is refused.
//
//	bearer path acts as the party profile         TestDelegationProfile_BearerActsAsTheHostTokenProfile
//	suspended between authorize and redemption   TestDelegationProfile_SuspendedProfileRefusesAndSpendsTheCode
//	gate withdrawn between authorize and redeem  TestDelegationProfile_GateWithdrawnRefusesAndSpendsTheCode
//	cookie path confirmation matches the token   TestDelegationProfile_CookieConfirmationNamesTheRedeemedProfile
//	profile only on a login_handoff              TestDelegationSchema_ProfileOnlyOnHandoff

import (
	"context"
	"net/http"
	"strings"
	"testing"

	svc "github.com/moduleforge/mod-users/api/internal/service"
)

// partyActor is an account that acts as an active party profile at the host.
type partyActor struct {
	acct      account
	userID    int64
	personal  int64
	profileID int64
	profUUID  string
	token     tokens // the host token acting as the party profile
}

func (s *stack) newPartyActor(t *testing.T) partyActor {
	t.Helper()
	a := s.register(t)
	uid := s.principalID(t, a.Email)
	pid, puuid := s.seedPartyProfile(t, uid, s.seedParty(t, uniq("Acme ")), "active")
	tok := s.do(t, http.MethodPost, "/v1/session/switch", a.tk.access(), map[string]string{"profile_uuid": puuid}).
		wantStatus(t, http.StatusOK).tok(t)
	if tok.Profile == nil || tok.Profile.UUID != puuid {
		t.Fatalf("switch acts as %+v, want the party profile %s", tok.Profile, puuid)
	}
	return partyActor{acct: a, userID: uid, personal: s.personalProfileID(t, uid), profileID: pid, profUUID: puuid, token: tok}
}

// refreshTokensOf counts the refresh tokens minted for a session.
func (s *stack) refreshTokensOf(t *testing.T, sessionUUID string) int64 {
	t.Helper()
	return s.scanInt64(t, "refresh tokens", `
SELECT count(*) FROM mod_users.session_refresh_tokens r JOIN mod_users.sessions s ON s.id = r.session_id
 WHERE s.uuid = $1::uuid`, sessionUUID)
}

func TestDelegationProfile_BearerActsAsTheHostTokenProfile(t *testing.T) {
	c := env.seedClient(t, false)
	p := env.newPartyActor(t)

	// The code is bound to the party profile the host token acts as.
	_, code, _ := env.authorize(t, p.token.access(), authorizeReq(c.slug, "s")).redirect(t)
	if got := env.scanInt64(t, "bound profile", `SELECT profile_id FROM mod_users.auth_challenges WHERE code_hash = $1`, svc.HashToken(code)); got != p.profileID {
		t.Fatalf("code bound to profile %d, want %d", got, p.profileID)
	}
	tk := env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).wantStatus(t, http.StatusOK).tok(t)
	if tk.Profile == nil || tk.Profile.UUID != p.profUUID {
		t.Fatalf("redeemed token acts as %+v, want the party profile %s (the chain would pick the personal profile %s)",
			tk.Profile, p.profUUID, env.profileUUID(t, p.personal))
	}
	if got := env.profileOf(t, tk.access()); got != p.profUUID {
		t.Errorf("prof claim = %s, want %s", got, p.profUUID)
	}

	// A delegation from the personal profile acts as the personal profile.
	personal := env.delegate(t, p.acct.tk.access(), env.seedClient(t, false))
	if personal.Profile == nil || personal.Profile.UUID != env.profileUUID(t, p.personal) {
		t.Fatalf("a delegation from the personal profile acts as %+v, want the personal profile", personal.Profile)
	}
}

func TestDelegationProfile_SuspendedProfileRefusesAndSpendsTheCode(t *testing.T) {
	c := env.seedClient(t, false)
	p := env.newPartyActor(t)

	_, code, _ := env.authorize(t, p.token.access(), authorizeReq(c.slug, "s")).redirect(t)
	env.exec(t, "suspend profile", `UPDATE profiles SET status = 'suspended' WHERE entity_id = $1`, p.profileID)

	// Refused, never landing on the chain's personal profile, and no token.
	r := env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code))
	r.wantStatus(t, http.StatusUnauthorized)
	if strings.Contains(string(r.raw), "access_token") {
		t.Fatalf("a refused redemption carried a token: %s", r.raw)
	}
	r.wantError(t, http.StatusUnauthorized, "users.profile_unavailable", "")

	var childUUID string
	if err := env.pool.QueryRow(context.Background(), `
SELECT c.uuid::text FROM mod_users.sessions c JOIN mod_users.sessions p ON p.id = c.parent_session_id
 WHERE p.uuid = $1::uuid AND c.app_id = $2`, p.token.Session.UUID, c.id).Scan(&childUUID); err != nil {
		t.Fatal(err)
	}
	if n := env.refreshTokensOf(t, childUUID); n != 0 {
		t.Errorf("a refused redemption minted %d refresh tokens", n)
	}
	// The refusal spent the code.
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).
		wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
}

func TestDelegationProfile_GateWithdrawnRefusesAndSpendsTheCode(t *testing.T) {
	c := env.seedClient(t, true)
	p := env.newPartyActor(t)
	env.grantLogin(t, p.profileID, c.id)

	_, code, _ := env.authorize(t, p.token.access(), authorizeReq(c.slug, "s")).redirect(t)
	// The personal profile is admitted, the party profile is not: the redemption
	// must not fall back to the admitted one.
	env.grantLogin(t, p.personal, c.id)
	env.exec(t, "withdraw grant", `DELETE FROM grants WHERE actor_id = $1 AND target_id = $2`, p.profileID, c.id)

	r := env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code))
	r.wantError(t, http.StatusUnauthorized, "users.profile_unavailable", "app_login_not_granted")
	if strings.Contains(string(r.raw), "access_token") {
		t.Fatalf("a refused redemption carried a token: %s", r.raw)
	}
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).
		wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
}

func TestDelegationProfile_CookieConfirmationNamesTheRedeemedProfile(t *testing.T) {
	c := env.seedClient(t, false)
	a, cookie := env.registerHost(t)
	uid := env.principalID(t, a.Email)
	_, puuid := env.seedPartyProfile(t, uid, env.seedParty(t, uniq("Acme ")), "active")
	// The party profile is the user's default, so the landing chain picks it.
	env.do(t, http.MethodPut, "/v1/me", a.tk.access(), map[string]any{"default_profile_uuid": puuid}).wantStatus(t, http.StatusOK)

	r := env.hostCall(t, "/v1/session/authorize", "", authorizeReq(c.slug, "st"), sameOrigin, cookie).wantStatus(t, http.StatusOK)
	var conf confirmation
	r.into(t, &conf)
	if conf.Account.Profile.UUID != puuid {
		t.Fatalf("confirmation names %s, want the party profile %s", conf.Account.Profile.UUID, puuid)
	}
	_, code, _ := env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "st"), sameOrigin, cookie).redirect(t)
	tk := env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).wantStatus(t, http.StatusOK).tok(t)
	if tk.Profile == nil || tk.Profile.UUID != conf.Account.Profile.UUID {
		t.Fatalf("redeemed token acts as %+v, want the confirmed profile %s", tk.Profile, conf.Account.Profile.UUID)
	}
}

func TestDelegationSchema_ProfileOnlyOnHandoff(t *testing.T) {
	a := env.register(t)
	uid := env.principalID(t, a.Email)
	profile := env.personalProfileID(t, uid)
	insert := func(kind string, profileID any) error {
		_, err := env.pool.Exec(context.Background(), `
INSERT INTO mod_users.auth_challenges (kind, principal_id, code_hash, expires_at, profile_id)
VALUES ($1, $2, $3, now() + interval '1 minute', $4)`, kind, uid, uniq("hash-"), profileID)
		return err
	}
	for _, kind := range []string{"email_code", "verify_identifier", "password_reset", "step_up"} {
		err := insert(kind, profile)
		if err == nil {
			t.Errorf("%s with a profile_id was inserted, want a CHECK violation", kind)
			continue
		}
		if code, constraint := pgCode(err); code != "23514" || constraint != "auth_challenges_profile_only_on_handoff" {
			t.Errorf("%s: SQLSTATE %s constraint %s, want 23514 auth_challenges_profile_only_on_handoff", kind, code, constraint)
		}
		if err := insert(kind, nil); err != nil {
			t.Errorf("%s without a profile_id: %v", kind, err)
		}
	}
	if err := insert("login_handoff", profile); err != nil {
		t.Errorf("login_handoff with a profile_id: %v", err)
	}
	if err := insert("login_handoff", nil); err != nil {
		t.Errorf("login_handoff without a profile_id: %v", err)
	}
}
