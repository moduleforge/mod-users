//go:build integration

package integration

// Singleton and managed mode run the same mod-users code and differ only in
// AUTH_HOST_URL. The suite composes the instances through composeStack, the
// one composition every instance of the suite uses, over one migrated
// database:
//
//   - the host: the stack the suite shares (AUTH_HOST_URL unset), behind the
//     host's CORS middleware, served by an httptest server;
//   - client apps A and B: AUTH_HOST_URL names the host, each pins its own
//     audience, holds only the host's public key and connects as a restricted
//     role shaped like a managed app (no session-table read, no mod_users
//     write);
//   - a singleton: a second stack with AUTH_HOST_URL unset and a signing key of
//     its own, signing in directly with app = its own slug.
//
//	the full managed sequence                                 TestAuthHostParity_ManagedTopology
//	same session and request assertions, same code path       TestAuthHostParity_SingletonAndManaged
//	route surface, no signing key on a client app             TestAuthHostParity_RouteSurface
//
// The static guards (AUTH_HOST_URL is read only in api/internal/config; no
// exported API takes a run-mode or install-mode parameter) run with the unit
// tests, in api/internal/config.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ---------------------------------------------------------------------------
// instances
// ---------------------------------------------------------------------------

// sqlTrace is a pgx.QueryTracer that records the text of every statement the
// traced pool runs.
type sqlTrace struct {
	mu      sync.Mutex
	stmts   []string
	denials []string
}

func (s *sqlTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	s.mu.Lock()
	s.stmts = append(s.stmts, d.SQL)
	s.mu.Unlock()
	return ctx
}

// TraceQueryEnd records the message of every statement the database refused
// with SQLSTATE 42501 (insufficient privilege).
func (s *sqlTrace) TraceQueryEnd(_ context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	var pgErr *pgconn.PgError
	if errors.As(d.Err, &pgErr) && pgErr.Code == "42501" {
		s.mu.Lock()
		s.denials = append(s.denials, pgErr.Message)
		s.mu.Unlock()
	}
}

func (s *sqlTrace) reset() {
	s.mu.Lock()
	s.stmts = nil
	s.denials = nil
	s.mu.Unlock()
}

// denied returns the messages of the 42501 refusals recorded since the last
// reset.
func (s *sqlTrace) denied() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.denials...)
}

// distinct returns the distinct statements recorded since the last reset,
// whitespace-normalized.
func (s *sqlTrace) distinct() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]bool, len(s.stmts))
	for _, q := range s.stmts {
		out[strings.Join(strings.Fields(q), " ")] = true
	}
	return out
}

// instance is one composed mod-users instance served over HTTP.
type instance struct {
	st    *stack
	srv   *httptest.Server
	trace *sqlTrace
}

func (i *instance) url() string { return i.srv.URL }

// call issues method path against the instance's server. body is nil, a string
// (verbatim) or a value (JSON); token is the bearer token when non-empty.
func (i *instance) call(t *testing.T, method, path, token string, body any, headers map[string]string) *resp {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, i.srv.URL+path, rd)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := i.srv.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, path, err)
	}
	return &resp{status: res.StatusCode, header: res.Header, raw: raw}
}

// newHostInstance serves the suite's shared stack as the authorization host,
// behind the host's CORS middleware with the registered client origins.
func newHostInstance(t *testing.T) *instance {
	t.Helper()
	srv := httptest.NewServer(corsHost(""))
	t.Cleanup(srv.Close)
	return &instance{st: env, srv: srv}
}

// clientApp is a managed app: a client-app instance and the app it serves.
type clientApp struct {
	*instance
	slug string
	id   int64
}

// newClientApp seeds an invite-only app, composes its client-app instance
// (AUTH_HOST_URL = hostURL, own audience pinned, verify-only keys, a
// restricted database role) and registers the instance's origin as the app's
// client origin at the host.
func newClientApp(t *testing.T, hostURL string) *clientApp {
	t.Helper()
	return newClientAppGrants(t, hostURL, managedAppGrants())
}

// newClientAppGrants is newClientApp over a restricted role holding exactly
// the privileges g (plus the public-schema ones every restricted role holds).
func newClientAppGrants(t *testing.T, hostURL string, g restrictedGrants) *clientApp {
	t.Helper()
	slug := uniq("managed-")
	id := env.seedApp(t, slug, true)
	cfg := clientAppConfigFor(t, slug, hostURL)
	tr := &sqlTrace{}
	pool := newRestrictedAppPoolGrants(t, g, true, tr)
	st, err := composeStack(context.Background(), pool, cfg, false, false)
	if err != nil {
		t.Fatalf("compose client app: %v", err)
	}
	srv := httptest.NewServer(st.handler)
	t.Cleanup(srv.Close)
	env.registerOrigins(t, slug, srv.URL)
	return &clientApp{instance: &instance{st: st, srv: srv, trace: tr}, slug: slug, id: id}
}

// newSingletonInstance composes a stack with AUTH_HOST_URL unset and a signing
// key of its own, over a pool connected as the database owner.
func newSingletonInstance(t *testing.T) *instance {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("signing key: %v", err)
	}
	tr := &sqlTrace{}
	poolCfg, err := pgxpool.ParseConfig(fmt.Sprintf("postgres://users:users@%s:%s/%s?sslmode=disable", resolveHost(), resolvePort(), integDB))
	if err != nil {
		t.Fatalf("parse DSN: %v", err)
	}
	poolCfg.ConnConfig.Tracer = tr
	pool, err := pgxpool.NewWithConfig(context.Background(), poolCfg)
	if err != nil {
		t.Fatalf("open singleton pool: %v", err)
	}
	t.Cleanup(pool.Close)
	st, err := composeStack(context.Background(), pool, testConfig(key), false, false)
	if err != nil {
		t.Fatalf("compose singleton: %v", err)
	}
	srv := httptest.NewServer(st.handler)
	t.Cleanup(srv.Close)
	return &instance{st: st, srv: srv, trace: tr}
}

// clientSPA is the fetch metadata and Origin of a call the client app's SPA
// makes against the host: cross-origin, JSON, no credentials.
func clientSPA(origin string) map[string]string {
	return map[string]string{"Origin": origin, "Sec-Fetch-Site": "cross-site"}
}

// ---------------------------------------------------------------------------
// 1. The managed sequence
// ---------------------------------------------------------------------------

func TestAuthHostParity_ManagedTopology(t *testing.T) {
	host := newHostInstance(t)
	appA := newClientApp(t, host.url())
	appB := newClientApp(t, host.url())

	// The user holds the login grant on both apps and signs in at the host.
	acct := env.register(t)
	principal := env.principalID(t, acct.Email)
	profile := env.personalProfileID(t, principal)
	env.grantLogin(t, profile, appA.id)
	env.grantLogin(t, profile, appB.id)
	hostTok := host.call(t, http.MethodPost, "/v1/auth/login", "",
		map[string]string{"email": acct.Email, "password": acct.Password}, sameOrigin).wantStatus(t, http.StatusOK).tok(t)

	hostSessions := func() int64 {
		return env.scanInt64(t, "host sessions", `
SELECT count(*) FROM mod_users.sessions WHERE principal_id = $1 AND parent_session_id IS NULL AND app_id IS NULL`, principal)
	}
	if n := hostSessions(); n != 2 { // registration's session and this sign-in
		t.Fatalf("host sessions before delegation = %d, want 2", n)
	}

	// Discovery: the host answers local; each client app answers remote with
	// the host's origin and its own slug.
	var disc struct {
		Mode         string `json:"mode"`
		APIBaseURL   string `json:"api_base_url"`
		AuthorizeURL string `json:"authorize_url"`
		ClientID     string `json:"client_id"`
	}
	host.call(t, http.MethodGet, "/v1/auth/host", "", nil, nil).wantStatus(t, http.StatusOK).into(t, &disc)
	if disc.Mode != "local" || disc.APIBaseURL != "" || disc.AuthorizeURL != "" || disc.ClientID != "" {
		t.Errorf("host discovery = %+v, want only mode local", disc)
	}
	for _, app := range []*clientApp{appA, appB} {
		disc = struct {
			Mode         string `json:"mode"`
			APIBaseURL   string `json:"api_base_url"`
			AuthorizeURL string `json:"authorize_url"`
			ClientID     string `json:"client_id"`
		}{}
		app.call(t, http.MethodGet, "/v1/auth/host", "", nil, nil).wantStatus(t, http.StatusOK).into(t, &disc)
		if disc.Mode != "remote" || disc.APIBaseURL != host.url() || disc.AuthorizeURL != host.url()+"/auth/authorize" || disc.ClientID != app.slug {
			t.Errorf("client app %s discovery = %+v, want remote at %s", app.slug, disc, host.url())
		}
	}

	// authorize is the host GUI's call (same-origin, bearer); redeem is the
	// client SPA's call (cross-origin, no credentials) and carries the CORS
	// answer of the registered origin.
	authorize := func(t *testing.T, app *clientApp, state string) string {
		t.Helper()
		origin, code, got := host.call(t, http.MethodPost, "/v1/session/authorize", hostTok.access(),
			authorizeReq(app.slug, state), sameOrigin).redirect(t)
		if origin != app.url() || got != state || code == "" {
			t.Fatalf("authorize for %s: origin %q state %q code %q, want origin %q state %q", app.slug, origin, got, code, app.url(), state)
		}
		return code
	}
	redeem := func(t *testing.T, app *clientApp, code string) tokens {
		t.Helper()
		r := host.call(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code), clientSPA(app.url()))
		r.wantStatus(t, http.StatusOK).wantCORSFor(t, "redeem for "+app.slug, app.url())
		return r.tok(t)
	}
	// business is a business-shaped authenticated request at a client app.
	business := func(t *testing.T, app *clientApp, token string) *resp {
		t.Helper()
		return app.call(t, http.MethodGet, "/v1/probe", token, nil, nil)
	}
	wantServed := func(t *testing.T, app *clientApp, tk tokens) {
		t.Helper()
		r := business(t, app, tk.access()).wantStatus(t, http.StatusOK)
		var p probe
		r.into(t, &p)
		if !p.Authenticated || p.PrincipalID != principal || p.SessionID != env.sessionID(t, tk.Session.UUID) {
			t.Errorf("request at %s: probe %+v, want the child session %s of principal %d", app.slug, p, tk.Session.UUID, principal)
		}
		if aud := claimsOf(t, tk.access())["aud"]; !audContains(aud, app.slug) {
			t.Errorf("token for %s: aud = %v", app.slug, aud)
		}
		app.call(t, http.MethodGet, "/v1/me", tk.access(), nil, nil).wantStatus(t, http.StatusOK)
	}
	wantRefused := func(t *testing.T, app *clientApp, token, what string) {
		t.Helper()
		r := business(t, app, token)
		if r.status != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401; body=%s", what, r.status, r.raw)
		}
		r.wantNoTokens(t, what)
	}

	// Open app A: authorize, redeem, a business request.
	childA := redeem(t, appA, authorize(t, appA, "state-a"))
	wantServed(t, appA, childA)

	// Open app B with the same host session and no new credential: no second
	// host session, factors and auth_time copied from the host session.
	childB := redeem(t, appB, authorize(t, appB, "state-b"))
	wantServed(t, appB, childB)
	if n := hostSessions(); n != 2 {
		t.Errorf("host sessions after delegating to A and B = %d, want 2 (no new sign-in)", n)
	}
	parent := env.sessionRow(t, hostTok.Session.UUID)
	for _, ch := range []tokens{childA, childB} {
		row := env.sessionRow(t, ch.Session.UUID)
		if !row.ParentSessionID.Valid || row.ParentSessionID.Int64 != parent.ID || !row.AuthTime.Time.Equal(parent.AuthTime.Time) {
			t.Errorf("child %s: parent %v auth_time %v, want parent %d auth_time %v", ch.Session.UUID, row.ParentSessionID, row.AuthTime.Time, parent.ID, parent.AuthTime.Time)
		}
	}

	// A's token is refused at B (and B's at A); the host's own token is refused
	// at a client app.
	wantRefused(t, appB, childA.access(), "A's token at B")
	wantRefused(t, appA, childB.access(), "B's token at A")
	wantRefused(t, appA, hostTok.access(), "the host's token at A")

	// Refresh at the host for A's child: the rotated tokens serve A.
	refreshed := host.call(t, http.MethodPost, "/v1/auth/token", "", refreshReq(childA), clientSPA(appA.url())).
		wantStatus(t, http.StatusOK).tok(t)
	if refreshed.Session.UUID != childA.Session.UUID || refreshed.refresh() == childA.refresh() {
		t.Errorf("refresh: session %s refresh rotated=%v, want the same session and a rotated refresh token",
			refreshed.Session.UUID, refreshed.refresh() != childA.refresh())
	}
	wantServed(t, appA, refreshed)

	// Child logout of A (the client SPA's call to the host) ends A only.
	host.call(t, http.MethodPost, "/v1/session/logout", refreshed.access(), nil, clientSPA(appA.url())).wantStatus(t, http.StatusNoContent)
	wantRefused(t, appA, refreshed.access(), "A after its child's logout")
	wantServed(t, appB, childB)
	host.call(t, http.MethodGet, "/v1/session", hostTok.access(), nil, nil).wantStatus(t, http.StatusOK)

	// Host logout ends B on its next request, and B's refresh fails.
	host.call(t, http.MethodPost, "/v1/session/logout", hostTok.access(), nil, nil).wantStatus(t, http.StatusNoContent)
	wantRefused(t, appB, childB.access(), "B after the host's logout")
	host.call(t, http.MethodPost, "/v1/auth/token", "", refreshReq(childB), clientSPA(appB.url())).
		wantError(t, http.StatusUnauthorized, "users.session_revoked", "")
}

// ---------------------------------------------------------------------------
// 2. Parity
// ---------------------------------------------------------------------------

// audienceFactsRE matches the audience-facts columns of the Authenticator's
// liveness statement: the one clause that differs between an instance that
// decides an audience from the registry and a client app that pins its own.
var audienceFactsRE = regexp.MustCompile(`i\.verified_at IS NOT NULL\),.*?COALESCE\(app\.invite_only`)

func withoutAudienceFacts(sql string) string {
	return audienceFactsRE.ReplaceAllString(sql, "i.verified_at IS NOT NULL), <audience facts> COALESCE(app.invite_only")
}

func TestAuthHostParity_SingletonAndManaged(t *testing.T) {
	host := newHostInstance(t)
	appA := newClientApp(t, host.url())
	single := newSingletonInstance(t)

	// The singleton's own app, invite-only like a managed one.
	slug := uniq("single-")
	singleApp := env.seedApp(t, slug, true)
	acct := env.register(t)
	principal := env.principalID(t, acct.Email)
	profile := env.personalProfileID(t, principal)
	env.grantLogin(t, profile, singleApp)
	env.grantLogin(t, profile, appA.id)

	// Singleton: direct login with app = its own slug. Managed: the host
	// session delegated to A.
	singleTok := single.call(t, http.MethodPost, "/v1/auth/login", "",
		map[string]string{"email": acct.Email, "password": acct.Password, "app": slug}, nil).wantStatus(t, http.StatusOK).tok(t)
	hostTok := host.call(t, http.MethodPost, "/v1/auth/login", "",
		map[string]string{"email": acct.Email, "password": acct.Password}, sameOrigin).wantStatus(t, http.StatusOK).tok(t)
	_, code, _ := host.call(t, http.MethodPost, "/v1/session/authorize", hostTok.access(), authorizeReq(appA.slug, "s"), sameOrigin).redirect(t)
	childTok := host.call(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code), clientSPA(appA.url())).wantStatus(t, http.StatusOK).tok(t)

	type subject struct {
		name  string
		app   *instance // serves the authenticated request
		token tokens
		// sessions is the instance that serves the session routes for the token.
		sessions *instance
		// end ends the token's session.
		end func(t *testing.T)
	}
	subjects := []subject{
		{"singleton", single, singleTok, single, func(t *testing.T) {
			single.call(t, http.MethodPost, "/v1/session/logout", singleTok.access(), nil, nil).wantStatus(t, http.StatusNoContent)
		}},
		{"managed", appA.instance, childTok, host, func(t *testing.T) {
			host.call(t, http.MethodPost, "/v1/session/logout", childTok.access(), nil, clientSPA(appA.url())).wantStatus(t, http.StatusNoContent)
		}},
	}

	// The same assertions against both: an authenticated request, the session
	// route's shape, and the refusal after the session ends.
	var sessionKeys, refusal [2]string
	var statements [2]map[string]bool
	for i, s := range subjects {
		t.Run(s.name, func(t *testing.T) {
			s.app.trace.reset()
			var p probe
			s.app.call(t, http.MethodGet, "/v1/probe", s.token.access(), nil, nil).wantStatus(t, http.StatusOK).into(t, &p)
			if !p.Authenticated || p.PrincipalID != principal || p.SessionID != env.sessionID(t, s.token.Session.UUID) {
				t.Fatalf("probe %+v, want the session %s of principal %d", p, s.token.Session.UUID, principal)
			}
			s.app.call(t, http.MethodGet, "/v1/me", s.token.access(), nil, nil).wantStatus(t, http.StatusOK)
			statements[i] = s.app.trace.distinct()

			cur := s.sessions.call(t, http.MethodGet, "/v1/session", s.token.access(), nil, clientSPA(s.app.url()))
			cur.wantStatus(t, http.StatusOK)
			var body map[string]any
			cur.into(t, &body)
			sessionKeys[i] = strings.Join(shapePaths("", body), ",")

			s.end(t)
			r := s.app.call(t, http.MethodGet, "/v1/probe", s.token.access(), nil, nil)
			r.wantStatus(t, http.StatusUnauthorized).wantNoTokens(t, s.name)
			code, detail := r.errCode(t)
			refusal[i] = code + "/" + detail
		})
	}
	if sessionKeys[0] != sessionKeys[1] {
		t.Errorf("GET /v1/session body members differ: singleton %q, managed %q", sessionKeys[0], sessionKeys[1])
	}
	if refusal[0] != refusal[1] {
		t.Errorf("the refusal of an ended session differs: singleton %q, managed %q", refusal[0], refusal[1])
	}

	// The same code path: the Authenticator of both runs the same
	// session_liveness statement (the audience-facts columns aside, which a
	// client app decides from its pinned audience instead of the registry),
	// and the instance as a whole runs the same statements.
	if statements[0] == nil || statements[1] == nil {
		t.Fatal("no statements recorded")
	}
	normalized := func(set map[string]bool) map[string]bool {
		out := make(map[string]bool, len(set))
		for q := range set {
			out[withoutAudienceFacts(q)] = true
		}
		return out
	}
	single0, managed0 := normalized(statements[0]), normalized(statements[1])
	livenessOf := func(set map[string]bool) []string {
		var out []string
		for q := range set {
			if strings.Contains(q, "mod_users.session_liveness(") {
				out = append(out, q)
			}
		}
		return out
	}
	if l := livenessOf(single0); len(l) != 1 {
		t.Fatalf("singleton ran %d session_liveness statements, want 1", len(l))
	}
	if l := livenessOf(managed0); len(l) != 1 || l[0] != livenessOf(single0)[0] {
		t.Errorf("the client app's liveness statement differs from the singleton's:\n app: %v\n singleton: %v", l, livenessOf(single0))
	}
	for q := range single0 {
		if !managed0[q] {
			t.Errorf("the singleton ran a statement the client app did not:\n%s", q)
		}
	}
	for q := range managed0 {
		if !single0[q] {
			t.Errorf("the client app ran a statement the singleton did not:\n%s", q)
		}
	}
}

// ---------------------------------------------------------------------------
// 3. Route surface
// ---------------------------------------------------------------------------

// shapePaths returns the sorted, de-duplicated member paths of a decoded JSON
// value, recursing through objects and array elements and ignoring the values
// themselves, so two bodies with the same nested member names compare equal
// while uuids, timestamps and tokens may differ.
func shapePaths(prefix string, v any) []string {
	set := map[string]bool{}
	var walk func(p string, v any)
	walk = func(p string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, child := range x {
				path := p + "." + k
				set[path] = true
				walk(path, child)
			}
		case []any:
			for _, child := range x {
				walk(p+"[]", child)
			}
		}
	}
	walk(prefix, v)
	return sortedKeys(set)
}

// routeSet is the "METHOD path" table of a composed router.
func routeSet(t *testing.T, h http.Handler) map[string]bool {
	t.Helper()
	routes, ok := h.(chi.Routes)
	if !ok {
		t.Fatalf("handler %T is not a chi router", h)
	}
	set := map[string]bool{}
	if err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		set[method+" "+route] = true
		return nil
	}); err != nil {
		t.Fatalf("walk: %v", err)
	}
	return set
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// sessionWritingRoutes are the routes that create, change or end session
// state or credentials; a client app mounts none of them.
var sessionWritingRoutes = []string{
	"POST /v1/auth/register", "POST /v1/auth/login", "POST /v1/auth/anonymous",
	"POST /v1/auth/email-code/request", "POST /v1/auth/email-code/verify",
	"POST /v1/auth/password-reset/request", "POST /v1/auth/password-reset/confirm",
	"POST /v1/auth/token", "POST /v1/auth/handoff",
	"GET /v1/auth/oidc/{provider}/start", "GET /v1/auth/oidc/{provider}/callback",
	"POST /v1/session/authorize", "POST /v1/session/logout", "POST /v1/session/switch", "POST /v1/session/fork",
	"POST /v1/session/step-up/password", "POST /v1/session/step-up/email-code/request",
	"POST /v1/session/step-up/email-code/verify", "POST /v1/session/step-up/oidc/{provider}/start",
	"POST /v1/impersonations/", "POST /v1/impersonations/current/renew", "DELETE /v1/impersonations/current",
	"PUT /v1/me/", "POST /v1/me/credentials/password", "POST /v1/me/credentials/ssh-keys",
	"POST /v1/me/credentials/oidc/{provider}/start", "DELETE /v1/me/sessions/{uuid}", "POST /v1/me/upgrade",
}

// clientAppSessionRoutes are the routes under the session-bearing prefixes
// that a client app mounts: discovery and the reads that touch no session
// table and write nothing.
var clientAppSessionRoutes = []string{
	"GET /v1/auth/host", "GET /v1/me/", "GET /v1/me/identifiers", "GET /v1/me/credentials",
}

// hostOnlyWriteRoutes are the principal and party administration writes: they
// write mod_users (or revoke sessions), so only the authorization host mounts
// them.
var hostOnlyWriteRoutes = []string{
	"POST /v1/principals/{uuid}/disable", "POST /v1/principals/{uuid}/enable",
	"POST /v1/principals/{uuid}/credentials/api-keys", "POST /v1/principals/{uuid}/credentials/ssh-keys",
	"DELETE /v1/principals/{uuid}/credentials/{credential_uuid}",
	"POST /v1/parties/{party_uuid}/profiles", "POST /v1/parties/{party_uuid}/managed-users",
	"PUT /v1/parties/{party_uuid}/authn-policy",
	"PUT /v1/parties/{party_uuid}/credential-authorizations/{credential_uuid}",
	"DELETE /v1/parties/{party_uuid}/credential-authorizations/{credential_uuid}",
	"PUT /v1/parties/{party_uuid}/confinements/{credential_uuid}",
	"DELETE /v1/parties/{party_uuid}/confinements/{credential_uuid}",
	"PATCH /v1/profiles/{uuid}",
}

// clientAppAdminReadRoutes are the principal and party reads a client app
// mounts.
var clientAppAdminReadRoutes = []string{
	"GET /v1/principals/", "GET /v1/principals/{uuid}", "GET /v1/principals/{uuid}/credentials",
	"GET /v1/parties/{party_uuid}/profiles", "GET /v1/parties/{party_uuid}/authn-policy",
	"GET /v1/parties/{party_uuid}/credential-authorizations",
}

var sessionPrefixes = []string{"/v1/auth", "/v1/session", "/v1/impersonations", "/v1/me", "/v1/oidc-config", "/v1/bootstrap"}

func hasAnyPrefix(path string, prefixes []string) bool {
	for _, p := range prefixes {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

func TestAuthHostParity_RouteSurface(t *testing.T) {
	host := newHostInstance(t)
	appA := newClientApp(t, host.url())
	single := newSingletonInstance(t)

	// A live child session at the client app: every refusal below is the
	// router's, not the authentication middleware's.
	acct := env.register(t)
	env.grantLogin(t, env.personalProfileID(t, env.principalID(t, acct.Email)), appA.id)
	hostTok := host.call(t, http.MethodPost, "/v1/auth/login", "",
		map[string]string{"email": acct.Email, "password": acct.Password}, sameOrigin).wantStatus(t, http.StatusOK).tok(t)
	_, code, _ := host.call(t, http.MethodPost, "/v1/session/authorize", hostTok.access(), authorizeReq(appA.slug, "s"), sameOrigin).redirect(t)
	child := host.call(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code), clientSPA(appA.url())).wantStatus(t, http.StatusOK).tok(t)

	hostRoutes := routeSet(t, env.handler)
	singleRoutes := routeSet(t, single.st.handler)
	remoteRoutes := routeSet(t, appA.st.handler)

	t.Run("a singleton mounts the host's routes: the same registrars", func(t *testing.T) {
		if strings.Join(sortedKeys(hostRoutes), "\n") != strings.Join(sortedKeys(singleRoutes), "\n") {
			t.Errorf("route tables differ:\n host: %v\n singleton: %v", sortedKeys(hostRoutes), sortedKeys(singleRoutes))
		}
	})

	suppressed := map[string]bool{}
	for r := range hostRoutes {
		if !remoteRoutes[r] {
			suppressed[r] = true
		}
	}
	for r := range remoteRoutes {
		if !hostRoutes[r] {
			t.Errorf("the client app mounts %q, which the host does not", r)
		}
	}

	t.Run("a client app mounts only discovery and the session-free reads under the session prefixes", func(t *testing.T) {
		got := map[string]bool{}
		for r := range remoteRoutes {
			_, path, _ := strings.Cut(r, " ")
			if hasAnyPrefix(path, sessionPrefixes) {
				got[r] = true
			}
		}
		want := map[string]bool{}
		for _, r := range clientAppSessionRoutes {
			want[r] = true
		}
		if strings.Join(sortedKeys(got), "\n") != strings.Join(sortedKeys(want), "\n") {
			t.Errorf("session-prefix routes of a client app:\n got  %v\n want %v", sortedKeys(got), sortedKeys(want))
		}
	})

	t.Run("every session-writing route is mounted at the host and suppressed at a client app", func(t *testing.T) {
		for _, r := range sessionWritingRoutes {
			if !hostRoutes[r] {
				t.Errorf("the host does not mount %q", r)
			}
			if !suppressed[r] {
				t.Errorf("the client app mounts %q", r)
			}
		}
	})

	t.Run("every host-only write route is mounted at the host and none at a client app", func(t *testing.T) {
		for _, r := range hostOnlyWriteRoutes {
			if !hostRoutes[r] {
				t.Errorf("the host does not mount %q", r)
			}
			if remoteRoutes[r] {
				t.Errorf("the client app mounts %q", r)
			}
		}
	})

	t.Run("a client app mounts the principal and party reads", func(t *testing.T) {
		for _, r := range clientAppAdminReadRoutes {
			if !hostRoutes[r] || !remoteRoutes[r] {
				t.Errorf("%q: host mounts=%v, client app mounts=%v, want both", r, hostRoutes[r], remoteRoutes[r])
			}
		}
		for r := range remoteRoutes {
			_, path, _ := strings.Cut(r, " ")
			if !hasAnyPrefix(path, []string{"/v1/principals", "/v1/parties", "/v1/profiles"}) {
				continue
			}
			found := false
			for _, want := range clientAppAdminReadRoutes {
				found = found || want == r
			}
			if !found {
				t.Errorf("the client app mounts %q, which is not a principal or party read", r)
			}
		}
	})

	fill := strings.NewReplacer(
		"{uuid}", "11111111-1111-1111-1111-111111111111", "{party_uuid}", "22222222-2222-2222-2222-222222222222",
		"{credential_uuid}", "33333333-3333-3333-3333-333333333333", "{provider}", "idp", "{id}", "idp")
	remotePaths := map[string]bool{}
	for r := range remoteRoutes {
		_, path, _ := strings.Cut(r, " ")
		remotePaths[path] = true
	}

	t.Run("a client app, authenticated, answers 404 for what it does not mount", func(t *testing.T) {
		for _, r := range sortedKeys(suppressed) {
			method, route, _ := strings.Cut(r, " ")
			// A path whose read is mounted refuses the other methods with 405.
			want := http.StatusNotFound
			if remotePaths[route] {
				want = http.StatusMethodNotAllowed
			}
			got := appA.call(t, method, fill.Replace(route), child.access(), `{}`, nil)
			if got.status != want {
				t.Errorf("client app %s = %d, want %d", r, got.status, want)
			}
		}
		for _, r := range sessionWritingRoutes {
			method, route, _ := strings.Cut(r, " ")
			if got := appA.call(t, method, fill.Replace(route), child.access(), `{}`, nil); got.status != http.StatusNotFound && got.status != http.StatusMethodNotAllowed {
				t.Errorf("client app %s = %d, want 404 (405 on a path whose read is mounted)", r, got.status)
			}
		}
		for _, r := range hostOnlyWriteRoutes {
			method, route, _ := strings.Cut(r, " ")
			if got := appA.call(t, method, fill.Replace(route), child.access(), `{}`, nil); got.status != http.StatusNotFound && got.status != http.StatusMethodNotAllowed {
				t.Errorf("client app %s = %d, want 404 (405 on a path whose read is mounted)", r, got.status)
			}
		}
	})

	t.Run("the host answers every session-writing route", func(t *testing.T) {
		mux := env.handler.(chi.Routes)
		for _, r := range sessionWritingRoutes {
			method, route, _ := strings.Cut(r, " ")
			path := fill.Replace(route)
			if !mux.Match(chi.NewRouteContext(), method, path) {
				t.Errorf("the host's router does not match %s", r)
				continue
			}
			// An unauthenticated or malformed call is refused by the handler
			// or its middleware, never by the router. The OIDC routes of an
			// unknown provider answer their own 404 and are matched above.
			if strings.Contains(route, "{provider}") {
				continue
			}
			if got := host.call(t, method, path, "", `{}`, sameOrigin); got.status == http.StatusNotFound || got.status == http.StatusMethodNotAllowed {
				t.Errorf("host %s = %d, want an answer from the handler", r, got.status)
			}
		}
	})

	t.Run("a client app needs no signing key", func(t *testing.T) {
		cfg := appA.st.cfg
		if cfg.LocalAuth.JWTSigningKey != nil || !cfg.LocalAuth.VerifyOnly || len(cfg.LocalAuth.JWTVerifyPublicKeys) == 0 {
			t.Errorf("client app LocalAuth: signing key set=%v verify-only=%v verify keys=%d, want no key, verify-only and the host's public key",
				cfg.LocalAuth.JWTSigningKey != nil, cfg.LocalAuth.VerifyOnly, len(cfg.LocalAuth.JWTVerifyPublicKeys))
		}
		if appA.st.signer != nil {
			t.Error("a client app holds a token signer")
		}
		// The host and the singleton do sign.
		if env.signer == nil || single.st.signer == nil {
			t.Error("a host or a singleton holds no token signer")
		}
	})
}
