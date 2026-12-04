//go:build integration

package integration

// The handoff and token rate limits of the auth host, driven end to end
// through a stack composed with low limits, behind the host's CORS middleware
// with the registered client origins. The suite's shared stack lifts these
// limits (every request of the suite comes from one address), so each case
// composes its own limited stack over the shared database. The limited stack
// trusts the httptest peer as a front-door proxy, so each case chooses its
// client addresses with X-Forwarded-For.
//
//	client-IP limit on token: 429 rate_limited, Retry-After,
//	  CORS for a client origin; other clients and spoofed
//	  leftmost X-Forwarded-For entries                       TestRateLimit_TokenPerClientIP
//	client-IP limit on handoff                               TestRateLimit_HandoffPerClientIP
//	per-code limit on handoff: no Retry-After, the code is
//	  left unconsumed and stays redeemable                   TestRateLimit_HandoffPerCode
//	per-lineage refresh-failure limit: successes never
//	  count, a refusal rotates nothing, other lineages and
//	  unknown tokens are unaffected                          TestRateLimit_RefreshLineageFailures
//	replay of a spent token on an exhausted lineage is reuse  TestRateLimit_UsedTokenReplayIsReuseOnExhaustedLineage

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/moduleforge/mod-users/api/internal/config"
	"github.com/moduleforge/mod-users/api/internal/server"
	svc "github.com/moduleforge/mod-users/api/internal/service"
)

// rateLimitPeer is the peer address of every httptest request.
const rateLimitPeer = "192.0.2.1"

// rateLimitedHost composes a stack over the shared database with the suite's
// signing key and the given limits, trusting rateLimitPeer as a front-door
// proxy, and wraps it in the host's CORS middleware with the registered
// client origins.
func rateLimitedHost(t *testing.T, set func(a *config.AuthConfig)) http.Handler {
	t.Helper()
	cfg := testConfig(env.signKey)
	cfg.Auth.TrustedProxies = []netip.Prefix{netip.MustParsePrefix(rateLimitPeer + "/32")}
	set(&cfg.Auth)
	st, err := composeStack(context.Background(), env.pool, cfg, false, false)
	if err != nil {
		t.Fatalf("compose limited stack: %v", err)
	}
	cors := &config.Config{
		DeployMode: config.DeployModeServerless,
		Server:     config.ServerConfig{Addr: ":0"},
	}
	cors.SetClientOriginLookup(server.NewClientOriginLookup(env.pool))
	_, r := server.New(cors)
	r.Mount("/", st.handler)
	return r
}

// fromClient is a client SPA's cross-origin call from origin, forwarded by
// the front-door proxy with the X-Forwarded-For value xff.
func fromClient(origin, xff string) map[string]string {
	return map[string]string{"Sec-Fetch-Site": "cross-site", "X-Forwarded-For": xff, "Origin": origin}
}

// wantRateLimited fails unless r is 429 rate_limited readable by origin, with
// a Retry-After in whole seconds within [1, 60] when withDelay and none
// otherwise.
func (r *resp) wantRateLimited(t *testing.T, what, origin string, withDelay bool) {
	t.Helper()
	r.wantError(t, http.StatusTooManyRequests, "rate_limited", "")
	r.wantNoTokens(t, what)
	r.wantCORSFor(t, what, origin)
	ra := r.header.Get("Retry-After")
	if !withDelay {
		if ra != "" {
			t.Errorf("%s: Retry-After = %q, want none", what, ra)
		}
		return
	}
	if secs, err := strconv.Atoi(ra); err != nil || secs < 1 || secs > 60 {
		t.Errorf("%s: Retry-After = %q, want integer seconds in [1, 60]", what, ra)
	}
	if got := r.header.Get("Access-Control-Expose-Headers"); !strings.Contains(got, "Retry-After") {
		t.Errorf("%s: Access-Control-Expose-Headers = %q, want Retry-After readable by the client", what, got)
	}
}

func jsonBody(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

func TestRateLimit_TokenPerClientIP(t *testing.T) {
	c := env.seedClient(t, false)
	h := rateLimitedHost(t, func(a *config.AuthConfig) { a.TokenRateLimit = 3 })
	bogus := jsonBody(t, map[string]string{"grant_type": "client_credentials", "client_id": "nope", "client_secret": "nope"})
	const client, other = "198.51.100.10", "198.51.100.11"

	for i := 0; i < 3; i++ {
		r := corsCall(h, http.MethodPost, "/v1/auth/token", c.origin, "", bogus, fromClient(c.origin, client))
		r.wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
	}
	// Every grant type counts toward one budget.
	a := env.register(t)
	corsCall(h, http.MethodPost, "/v1/auth/token", c.origin, "", jsonBody(t, refreshReq(a.tk)), fromClient(c.origin, client)).
		wantRateLimited(t, "refresh over the client-IP limit", c.origin, true)
	// The refusal rotated nothing: the refresh token still works.
	env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(a.tk)).wantStatus(t, http.StatusOK)
	// A spoofed leftmost entry does not move the client to another key.
	corsCall(h, http.MethodPost, "/v1/auth/token", c.origin, "", bogus, fromClient(c.origin, "203.0.113.99, "+client)).
		wantRateLimited(t, "spoofed leftmost entry", c.origin, true)
	// Another client keeps its own budget.
	corsCall(h, http.MethodPost, "/v1/auth/token", c.origin, "", bogus, fromClient(c.origin, other)).
		wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
}

func TestRateLimit_HandoffPerClientIP(t *testing.T) {
	c := env.seedClient(t, false)
	h := rateLimitedHost(t, func(a *config.AuthConfig) { a.HandoffRateLimit = 2 })
	const client, other = "198.51.100.20", "2001:db8::20"

	for i := 0; i < 2; i++ {
		corsCall(h, http.MethodPost, "/v1/auth/handoff", c.origin, "", jsonBody(t, handoffBody(uniq("unknown-code-"))), fromClient(c.origin, client)).
			wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
	}
	host := env.register(t).tk
	_, code, _ := env.authorize(t, host.access(), authorizeReq(c.slug, "s")).redirect(t)
	corsCall(h, http.MethodPost, "/v1/auth/handoff", c.origin, "", jsonBody(t, handoffBody(code)), fromClient(c.origin, client)).
		wantRateLimited(t, "handoff over the client-IP limit", c.origin, true)
	// The refusal came before the code was read: another client redeems it.
	corsCall(h, http.MethodPost, "/v1/auth/handoff", c.origin, "", jsonBody(t, handoffBody(code)), fromClient(c.origin, other)).
		wantStatus(t, http.StatusOK)
}

func TestRateLimit_HandoffPerCode(t *testing.T) {
	c := env.seedClient(t, false)
	h := rateLimitedHost(t, func(a *config.AuthConfig) { a.HandoffCodeRateLimit = 2 })
	host := env.register(t).tk
	_, code, _ := env.authorize(t, host.access(), authorizeReq(c.slug, "s")).redirect(t)

	// Calls naming the code count from any address; a missing verifier is
	// refused before the code is read and leaves it usable.
	for i, ip := range []string{"198.51.100.30", "198.51.100.31"} {
		r := corsCall(h, http.MethodPost, "/v1/auth/handoff", c.origin, "", jsonBody(t, map[string]string{"code": code}), fromClient(c.origin, ip))
		if r.status != http.StatusBadRequest {
			t.Fatalf("call %d without a verifier = %d, want 400; body=%s", i+1, r.status, r.raw)
		}
	}
	corsCall(h, http.MethodPost, "/v1/auth/handoff", c.origin, "", jsonBody(t, handoffBody(code)), fromClient(c.origin, "198.51.100.32")).
		wantRateLimited(t, "handoff over the per-code limit", c.origin, false)

	// The limiter consumed nothing: the code is unconsumed and its session
	// holds no refresh token.
	if n := env.scanInt64(t, "unconsumed code", `
SELECT count(*) FROM mod_users.auth_challenges WHERE code_hash = $1 AND consumed_at IS NULL`, svc.HashToken(code)); n != 1 {
		t.Fatalf("the refused code is consumed")
	}
	if n := env.scanInt64(t, "refresh tokens", `
SELECT count(*) FROM mod_users.session_refresh_tokens r JOIN mod_users.auth_challenges c ON c.session_id = r.session_id
 WHERE c.code_hash = $1`, svc.HashToken(code)); n != 0 {
		t.Fatalf("the refused redemption minted %d refresh tokens", n)
	}
	// Redemption follows its own rules: outside this limit the code redeems
	// once, and then it is spent.
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).wantStatus(t, http.StatusOK)
	env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).wantError(t, http.StatusUnauthorized, "users.invalid_credentials", "")
}

func TestRateLimit_RefreshLineageFailures(t *testing.T) {
	c := env.seedClient(t, false)
	h := rateLimitedHost(t, func(a *config.AuthConfig) { a.RefreshFailureLimit = 2 })
	refresh := func(t *testing.T, body map[string]string) *resp {
		t.Helper()
		return corsCall(h, http.MethodPost, "/v1/auth/token", c.origin, "", jsonBody(t, body), fromClient(c.origin, "198.51.100.40"))
	}
	a := env.register(t)
	tk := a.tk

	// Successful refreshes never count, however many.
	for i := 0; i < 5; i++ {
		tk = refresh(t, refreshReq(tk)).wantStatus(t, http.StatusOK).tok(t)
	}
	// Unknown tokens resolve to no lineage and count toward none.
	for i := 0; i < 5; i++ {
		refresh(t, refreshWith(uniq("unknown-refresh-"), tk.Profile.UUID)).
			wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
	}
	// Failed refreshes of the lineage count: a profile the session does not
	// hold is refused and leaves the token usable.
	notHeld := uuid.NewString()
	for i := 0; i < 2; i++ {
		refresh(t, refreshWith(tk.refresh(), notHeld)).
			wantError(t, http.StatusUnauthorized, "users.profile_unavailable", "not_held")
	}
	refresh(t, refreshReq(tk)).wantRateLimited(t, "refresh of an exhausted lineage", c.origin, false)
	// The refusal wrote nothing: the token is unrotated and still refreshes
	// where the lineage has budget left.
	if n := env.scanInt64(t, "unrotated refresh token", `
SELECT count(*) FROM mod_users.session_refresh_tokens WHERE token_hash = $1 AND used_at IS NULL`, svc.HashToken(tk.refresh())); n != 1 {
		t.Fatal("the refused refresh used the token")
	}
	env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(tk)).wantStatus(t, http.StatusOK)
	// Another lineage keeps its own budget.
	b := env.register(t)
	refresh(t, refreshReq(b.tk)).wantStatus(t, http.StatusOK)
}

// A spent token replayed after its lineage has exhausted the failure budget is
// reuse, not a rate limit: the session is revoked and the answer is 401. An
// unspent, live token of the same lineage is still refused with the limit.
func TestRateLimit_UsedTokenReplayIsReuseOnExhaustedLineage(t *testing.T) {
	c := env.seedClient(t, false)
	h := rateLimitedHost(t, func(a *config.AuthConfig) { a.RefreshFailureLimit = 2 })
	refresh := func(t *testing.T, body map[string]string) *resp {
		t.Helper()
		return corsCall(h, http.MethodPost, "/v1/auth/token", c.origin, "", jsonBody(t, body), fromClient(c.origin, "198.51.100.41"))
	}
	a := env.register(t)
	used := a.tk
	live := refresh(t, refreshReq(used)).wantStatus(t, http.StatusOK).tok(t)

	// Exhaust the lineage with failed refreshes of the live token.
	notHeld := uuid.NewString()
	for i := 0; i < 2; i++ {
		refresh(t, refreshWith(live.refresh(), notHeld)).
			wantError(t, http.StatusUnauthorized, "users.profile_unavailable", "not_held")
	}
	// The unspent token of the exhausted lineage is limited and stays unrotated.
	refresh(t, refreshReq(live)).wantRateLimited(t, "unspent token of an exhausted lineage", c.origin, false)

	// The spent token is reuse, whatever the lineage's failure count.
	refresh(t, refreshReq(used)).wantError(t, http.StatusUnauthorized, "users.refresh_reuse", "")
	var reason string
	if err := env.pool.QueryRow(context.Background(),
		`SELECT revoke_reason FROM mod_users.sessions WHERE uuid = $1::uuid`, used.Session.UUID).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	if reason != "refresh_reuse" {
		t.Errorf("revoke_reason = %q, want refresh_reuse", reason)
	}
}
