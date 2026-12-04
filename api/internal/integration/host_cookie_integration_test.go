//go:build integration

package integration

// The host cookie (mf_host_session): set on host sign-in, read only by POST
// /v1/session/authorize and POST /v1/session/logout behind the request
// checks, resolving only a live host session, cleared on host logout.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/moduleforge/mod-users/api/internal/auth"
	"github.com/moduleforge/mod-users/api/internal/config"
	svc "github.com/moduleforge/mod-users/api/internal/service"
)

// sameOrigin is the fetch metadata of a same-origin call from the host GUI.
var sameOrigin = map[string]string{"Sec-Fetch-Site": "same-origin"}

// hostSignIn posts body as JSON to a sign-in route as a same-origin call from the
// host GUI, the only call that receives the host cookie.
func (s *stack) hostSignIn(t *testing.T, path string, body any) *resp {
	t.Helper()
	return s.hostCall(t, path, "", body, sameOrigin)
}

// hostCall posts body as JSON to path with headers, the bearer token when
// non-empty, and one host cookie per value in cookies. A "Host" key in headers
// sets the request's r.Host.
func (s *stack) hostCall(t *testing.T, path, token string, body any, headers map[string]string, cookies ...string) *resp {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		if http.CanonicalHeaderKey(k) == "Host" {
			// The server reads the request host from r.Host, not from a header.
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, c := range cookies {
		req.Header.Add("Cookie", auth.HostCookieName+"="+c)
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	return &resp{status: rec.Code, header: rec.Header(), raw: rec.Body.Bytes()}
}

// withCookies issues method path with only the host cookies (no bearer).
func (s *stack) withCookies(t *testing.T, method, path string, cookies ...string) *resp {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	for _, c := range cookies {
		req.Header.Add("Cookie", auth.HostCookieName+"="+c)
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, req)
	return &resp{status: rec.Code, header: rec.Header(), raw: rec.Body.Bytes()}
}

// hostCookies returns the host cookies the response sets.
func (r *resp) hostCookies() []*http.Cookie {
	var out []*http.Cookie
	for _, c := range (&http.Response{Header: r.header}).Cookies() {
		if c.Name == auth.HostCookieName {
			out = append(out, c)
		}
	}
	return out
}

// hostCookieValue requires the response to set the host cookie on its two
// paths with the scoped attributes, and returns its value.
func (r *resp) hostCookieValue(t *testing.T, wantExpires time.Time) string {
	t.Helper()
	cs := r.hostCookies()
	if len(cs) != 2 {
		t.Fatalf("host cookies set = %d (%v), want 2", len(cs), r.header.Values("Set-Cookie"))
	}
	paths := []string{"/v1/session/authorize", "/v1/session/logout"}
	for i, c := range cs {
		if c.Path != paths[i] || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Domain != "" {
			t.Errorf("cookie %d: path %q httponly %v secure %v samesite %v domain %q", i, c.Path, c.HttpOnly, c.Secure, c.SameSite, c.Domain)
		}
		if c.Value != cs[0].Value || len(c.Value) != 43 {
			t.Errorf("cookie %d value %q: want one 43-character value on both paths", i, c.Value)
		}
		if !wantExpires.IsZero() && !c.Expires.Equal(wantExpires.Truncate(time.Second)) {
			t.Errorf("cookie %d Expires %v, want the session's expires_at %v", i, c.Expires, wantExpires)
		}
		if c.MaxAge <= 0 || time.Duration(c.MaxAge)*time.Second > time.Until(wantExpires)+time.Second {
			t.Errorf("cookie %d Max-Age %d outlives the session (expires %v)", i, c.MaxAge, wantExpires)
		}
	}
	return cs[0].Value
}

// wantNoHostCookie requires the response to set no host cookie.
func (r *resp) wantNoHostCookie(t *testing.T, what string) {
	t.Helper()
	if cs := r.hostCookies(); len(cs) != 0 {
		t.Fatalf("%s set the host cookie: %v", what, r.header.Values("Set-Cookie"))
	}
}

// wantHostCookieCleared requires the response to clear the host cookie on
// both paths.
func (r *resp) wantHostCookieCleared(t *testing.T) {
	t.Helper()
	cs := r.hostCookies()
	if len(cs) != 2 {
		t.Fatalf("cleared host cookies = %d (%v), want 2", len(cs), r.header.Values("Set-Cookie"))
	}
	paths := []string{"/v1/session/authorize", "/v1/session/logout"}
	for i, c := range cs {
		if c.Value != "" || c.MaxAge >= 0 || c.Path != paths[i] || !c.HttpOnly || !c.Secure ||
			c.SameSite != http.SameSiteStrictMode || c.Domain != "" {
			t.Errorf("cleared cookie %d = %+v, want an empty Max-Age=0 cookie with the set attributes", i, c)
		}
	}
}

// registerHost registers an account and returns it with the host cookie its
// registration set.
func (s *stack) registerHost(t *testing.T) (account, string) {
	t.Helper()
	email := uniq("user") + "@example.test"
	r := s.hostSignIn(t, "/v1/auth/register", map[string]string{
		"email": email, "password": testPassword, "given_name": "Test", "family_name": "User",
	}).wantStatus(t, http.StatusCreated)
	a := account{Email: email, Password: testPassword, tk: r.tok(t)}
	return a, r.hostCookieValue(t, s.sessionRow(t, a.tk.Session.UUID).ExpiresAt.Time)
}

// cookieDigestOf returns the stored digest of the session's host cookie, nil
// when it has none.
func (s *stack) cookieDigestOf(t *testing.T, sessionUUID string) []byte {
	t.Helper()
	var digest []byte
	err := s.pool.QueryRow(context.Background(), `
SELECT c.cookie_hash FROM mod_users.host_session_cookies c
  JOIN mod_users.sessions s ON s.id = c.session_id WHERE s.uuid = $1::uuid`, sessionUUID).Scan(&digest)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		t.Fatalf("read cookie digest: %v", err)
	}
	return digest
}

// confirmation is the cookie path's answer to authorize without confirm.
type confirmation struct {
	ConfirmationRequired bool `json:"confirmation_required"`
	Account              struct {
		Email   *string     `json:"email"`
		Profile profileView `json:"profile"`
	} `json:"account"`
	ClientApp struct {
		ClientID string `json:"client_id"`
		Name     string `json:"name"`
	} `json:"client_app"`
}

func confirmReq(slug, state string) map[string]any {
	b := authorizeReq(slug, state)
	b["confirm"] = true
	return b
}

func TestHostCookie_SetOnHostSignIn(t *testing.T) {
	env.seedClient(t, false) // the host serves authorize for a client app

	// Registration: the value's digest is stored for the new session.
	a, first := env.registerHost(t)
	sum := sha256.Sum256([]byte(first))
	if got := env.cookieDigestOf(t, a.tk.Session.UUID); !bytes.Equal(got, sum[:]) {
		t.Fatalf("stored digest %x, want the SHA-256 of the cookie value", got)
	}
	if strings.Contains(string(env.do(t, http.MethodGet, "/v1/session", a.tk.access(), nil).raw), first) {
		t.Error("the cookie value leaked into a response body")
	}

	// Password login: a fresh value for the new session; the earlier session
	// and its reference stay as they were.
	r := env.hostSignIn(t, "/v1/auth/login", map[string]string{"email": a.Email, "password": a.Password}).wantStatus(t, http.StatusOK)
	tk := r.tok(t)
	second := r.hostCookieValue(t, env.sessionRow(t, tk.Session.UUID).ExpiresAt.Time)
	if second == first {
		t.Fatal("a new sign-in reused the earlier cookie value")
	}
	// The earlier session's cookie still resolves it (a 400 for the empty
	// body, past authentication).
	env.withCookies(t, http.MethodPost, "/v1/session/authorize", first).wantStatus(t, http.StatusBadRequest)

	// Email-code sign-in.
	env.verifyRegisteredEmail(t, a)
	seen := env.mail.count(a.Email)
	env.do(t, http.MethodPost, "/v1/auth/email-code/request", "", map[string]string{"email": a.Email}).wantStatus(t, http.StatusNoContent)
	code := env.mail.codeAfter(t, a.Email, seen)
	r = env.hostSignIn(t, "/v1/auth/email-code/verify", map[string]string{"email": a.Email, "code": code}).wantStatus(t, http.StatusOK)
	r.hostCookieValue(t, env.sessionRow(t, r.tok(t).Session.UUID).ExpiresAt.Time)

	// Guest sign-in.
	r = env.hostSignIn(t, "/v1/auth/anonymous", map[string]string{"device_id": uniq("dev")}).wantStatus(t, http.StatusCreated)
	r.hostCookieValue(t, env.sessionRow(t, r.tok(t).Session.UUID).ExpiresAt.Time)

	// OIDC: the session is created at the callback and its cookie is set by
	// the handoff exchange that hands it to the tab.
	pid := env.addProvider(t, config.Provider{JITMode: config.JITModeBYO})
	env.idpReturns(t, idpIdentity(uniq("hc")+"@example.test", true), auth.StatePayload{})
	status, frag, loc := env.callback(t, pid)
	if status != http.StatusFound || frag.Get("handoff") == "" {
		t.Fatalf("callback = %d %q", status, loc)
	}
	r = env.hostSignIn(t, "/v1/auth/handoff", handoffBody(frag.Get("handoff"))).wantStatus(t, http.StatusOK)
	r.hostCookieValue(t, env.sessionRow(t, r.tok(t).Session.UUID).ExpiresAt.Time)

	// A session signed in to an app with no registered origin (not the host's
	// default audience) carries that app's audience: no cookie, and no
	// reference row. A registered client app refuses the sign-in outright.
	otherApp := uniq("hc-other-")
	env.seedApp(t, otherApp, false)
	r = env.hostSignIn(t, "/v1/auth/login", map[string]string{"email": a.Email, "password": a.Password, "app": otherApp}).
		wantStatus(t, http.StatusOK)
	r.wantNoHostCookie(t, "another audience's sign-in")
	if env.cookieDigestOf(t, r.tok(t).Session.UUID) != nil {
		t.Error("another audience's session holds a host cookie reference")
	}

	// Refresh, fork and switch create no new host session and set nothing.
	env.do(t, http.MethodPost, "/v1/auth/token", "", refreshReq(tk)).wantStatus(t, http.StatusOK).wantNoHostCookie(t, "refresh")
	env.do(t, http.MethodPost, "/v1/session/fork", tk.access(), nil).wantStatus(t, http.StatusOK).wantNoHostCookie(t, "fork")
	env.do(t, http.MethodPost, "/v1/session/switch", tk.access(), map[string]string{"profile_uuid": tk.Profile.UUID}).
		wantStatus(t, http.StatusOK).wantNoHostCookie(t, "switch")
}

// signInRefusals are request shapes that fail the host cookie's request
// checks: each sign-in still answers its token response, with no cookie.
var signInRefusals = map[string]map[string]string{
	"cross-site text/plain":        {"Sec-Fetch-Site": "cross-site", "Content-Type": "text/plain"},
	"same-site sibling":            {"Sec-Fetch-Site": "same-site"},
	"foreign Origin":               {"Origin": "https://evil.example.test"},
	"null Origin":                  {"Origin": "null"},
	"no fetch metadata, no Origin": {},
	"same-origin text/plain":       {"Sec-Fetch-Site": "same-origin", "Content-Type": "text/plain"},
}

// signInPasses are request shapes that pass the request checks: a same-origin
// call, and, without fetch metadata, the host's own Origin.
var signInPasses = map[string]map[string]string{
	"same-origin":                sameOrigin,
	"host Origin, no fetch data": {"Origin": "http://gui.test"},
}

// Every sign-in sets the cookie only on a request that passes the request
// checks; any other request gets its token response and no cookie.
func TestHostCookie_SignInRequestChecks(t *testing.T) {
	env.seedClient(t, false)
	a, _ := env.registerHost(t)
	pid := env.addProvider(t, config.Provider{JITMode: config.JITModeBYO})
	device := uniq("dev")
	var guest struct {
		DeviceToken string `json:"device_token"`
	}
	env.hostSignIn(t, "/v1/auth/anonymous", map[string]string{"device_id": device}).wantStatus(t, http.StatusCreated).into(t, &guest)

	type route struct {
		name   string
		status int
		call   func(t *testing.T, headers map[string]string) *resp
	}
	routes := []route{
		{"login", http.StatusOK, func(t *testing.T, h map[string]string) *resp {
			return env.hostCall(t, "/v1/auth/login", "", map[string]string{"email": a.Email, "password": a.Password}, h)
		}},
		{"register", http.StatusCreated, func(t *testing.T, h map[string]string) *resp {
			return env.hostCall(t, "/v1/auth/register", "", map[string]string{
				"email": uniq("user") + "@example.test", "password": testPassword, "given_name": "Test", "family_name": "User",
			}, h)
		}},
		{"email-code verify", http.StatusOK, func(t *testing.T, h map[string]string) *resp {
			// A fresh account per call: a code request has a per-email cooldown.
			u := env.register(t)
			env.verifyRegisteredEmail(t, u)
			seen := env.mail.count(u.Email)
			env.do(t, http.MethodPost, "/v1/auth/email-code/request", "", map[string]string{"email": u.Email}).wantStatus(t, http.StatusNoContent)
			code := env.mail.codeAfter(t, u.Email, seen)
			return env.hostCall(t, "/v1/auth/email-code/verify", "", map[string]string{"email": u.Email, "code": code}, h)
		}},
		{"new guest", http.StatusCreated, func(t *testing.T, h map[string]string) *resp {
			return env.hostCall(t, "/v1/auth/anonymous", "", map[string]string{"device_id": uniq("dev")}, h)
		}},
		{"guest device token", http.StatusOK, func(t *testing.T, h map[string]string) *resp {
			return env.hostCall(t, "/v1/auth/anonymous", "", map[string]string{"device_id": device, "device_token": guest.DeviceToken}, h)
		}},
		{"handoff", http.StatusOK, func(t *testing.T, h map[string]string) *resp {
			env.idpReturns(t, idpIdentity(uniq("hc")+"@example.test", true), auth.StatePayload{})
			status, frag, loc := env.callback(t, pid)
			if status != http.StatusFound || frag.Get("handoff") == "" {
				t.Fatalf("callback = %d %q", status, loc)
			}
			return env.hostCall(t, "/v1/auth/handoff", "", handoffBody(frag.Get("handoff")), h)
		}},
	}
	for _, rt := range routes {
		for name, headers := range signInRefusals {
			r := rt.call(t, headers).wantStatus(t, rt.status)
			r.tok(t)
			r.wantNoHostCookie(t, rt.name+" "+name)
		}
		for name, headers := range signInPasses {
			r := rt.call(t, headers).wantStatus(t, rt.status)
			if cs := r.hostCookies(); len(cs) != 2 {
				t.Fatalf("%s %s: host cookies = %v, want 2", rt.name, name, r.header.Values("Set-Cookie"))
			}
			r.hostCookieValue(t, env.sessionRow(t, r.tok(t).Session.UUID).ExpiresAt.Time)
		}
	}
}

// The first-run bootstrap applies the same request checks; each request
// shape bootstraps a fresh database.
func TestHostCookie_BootstrapRequestChecks(t *testing.T) {
	bootstrap := func(t *testing.T, headers map[string]string) *resp {
		t.Helper()
		s := freshStack(t)
		s.seedClient(t, false)
		token := s.mintSetupToken(t)
		h := map[string]string{"X-Setup-Token": token}
		for k, v := range headers {
			h[k] = v
		}
		r := s.hostCall(t, "/v1/bootstrap", "", bootstrapBody("admin@operator.test", orgOperator()), h).
			wantStatus(t, http.StatusCreated)
		r.tok(t)
		return r
	}
	for name, headers := range signInRefusals {
		bootstrap(t, headers).wantNoHostCookie(t, "bootstrap "+name)
	}
	for name, headers := range signInPasses {
		if cs := bootstrap(t, headers).hostCookies(); len(cs) != 2 {
			t.Fatalf("bootstrap %s: host cookies = %d, want 2", name, len(cs))
		}
	}
}

// A client app (AUTH_HOST_URL set) never issues the cookie, and neither does
// a host that serves authorize for no client app.
func TestHostCookie_NotSetByAClientAppOrASingleton(t *testing.T) {
	env.seedClient(t, false)
	a := env.register(t)
	cred := env.scanInt64(t, "password credential", `
SELECT c.id FROM mod_users.credentials c WHERE c.principal_id = $1 AND c.kind = 'password'`, env.principalID(t, a.Email))

	clientCfg := svc.SessionConfigFrom(env.cfg)
	clientCfg.IssueHostCookies = false
	client := svc.NewSessionService(env.pool, env.q, env.coreQ, env.az, env.group, env.signer, env.chal, clientCfg)
	resp, err := client.LoginWithPassword(context.Background(), svc.LoginInput{Email: a.Email, Password: a.Password})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if resp.HostCookie() != nil || env.cookieDigestOf(t, resp.Session.UUID.String()) != nil {
		t.Fatal("a client app issued a host cookie")
	}

	// A singleton: no client app registered an origin (rolled back after).
	err = pgx.BeginFunc(context.Background(), env.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(context.Background(), `DELETE FROM mod_users.app_client_origins`); err != nil {
			return err
		}
		resp, err := env.sessions.StartSessionInTx(context.Background(), tx, svc.StartSessionInput{
			PrincipalID: env.principalID(t, a.Email), Factors: []svc.Factor{{CredentialID: cred}},
		})
		if err != nil {
			return err
		}
		if resp.HostCookie() != nil {
			t.Error("a host serving authorize for no client app issued a host cookie")
		}
		return errRollback
	})
	if err != nil && err != errRollback {
		t.Fatal(err)
	}
}

// TestHostCookie_ArchivedClientAppsServeNoAuthorize shows that only an
// unarchived app's registered origin makes the host serve authorize.
func TestHostCookie_ArchivedClientAppsServeNoAuthorize(t *testing.T) {
	env.seedClient(t, false)
	a := env.register(t)
	signIn := func() *resp {
		return env.hostSignIn(t, "/v1/auth/login", map[string]string{"email": a.Email, "password": a.Password}).wantStatus(t, http.StatusOK)
	}
	rows := func() int64 {
		return env.scanInt64(t, "host cookie rows", `SELECT count(*) FROM mod_users.host_session_cookies`)
	}

	// Archive every live app that registered an origin; restore them after.
	rs, err := env.pool.Query(context.Background(), `
SELECT DISTINCT e.id FROM public.entities e
  JOIN mod_users.app_client_origins o ON o.app_id = e.id WHERE e.archived_at IS NULL`)
	if err != nil {
		t.Fatalf("list live client apps: %v", err)
	}
	ids, err := pgx.CollectRows(rs, pgx.RowTo[int64])
	if err != nil {
		t.Fatalf("collect live client apps: %v", err)
	}
	restore := func() {
		env.exec(t, "unarchive apps", `UPDATE public.entities SET archived_at = NULL WHERE id = ANY($1)`, ids)
	}
	env.exec(t, "archive apps", `UPDATE public.entities SET archived_at = now() WHERE id = ANY($1)`, ids)
	t.Cleanup(func() {
		_, _ = env.pool.Exec(context.Background(), `UPDATE public.entities SET archived_at = NULL WHERE id = ANY($1)`, ids)
	})

	before := rows()
	signIn().wantNoHostCookie(t, "a sign-in on a host whose client apps are all archived")
	if got := rows(); got != before {
		t.Fatalf("host cookie rows = %d, want %d with every client app archived", got, before)
	}

	restore()
	r := signIn()
	if len(r.hostCookies()) == 0 {
		t.Fatalf("a sign-in with an unarchived client app set no host cookie")
	}
	if got := rows(); got != before+1 {
		t.Fatalf("host cookie rows = %d, want %d with a client app unarchived", got, before+1)
	}
}

type rollback struct{}

func (rollback) Error() string { return "rollback" }

var errRollback error = rollback{}

func TestHostCookie_AuthorizeWithTheCookie(t *testing.T) {
	c := env.seedClient(t, false)
	a, cookie := env.registerHost(t)
	host := env.sessionRow(t, a.tk.Session.UUID)

	// Without confirm: every check runs, no code and no child.
	r := env.hostCall(t, "/v1/session/authorize", "", authorizeReq(c.slug, "st"), sameOrigin, cookie).wantStatus(t, http.StatusOK)
	var conf confirmation
	r.into(t, &conf)
	if !conf.ConfirmationRequired || conf.Account.Email == nil || *conf.Account.Email != strings.ToLower(a.Email) ||
		conf.Account.Profile.UUID == "" || conf.ClientApp.ClientID != c.slug || conf.ClientApp.Name != "App "+c.slug {
		t.Fatalf("confirmation = %s", r.raw)
	}
	for _, leak := range []string{"redirect_url", "code", "access_token", "refresh_token"} {
		if strings.Contains(string(r.raw), `"`+leak+`"`) {
			t.Errorf("the confirmation carried %s: %s", leak, r.raw)
		}
	}
	if n := env.childRows(t, a.tk.Session.UUID, c.id); n != 0 {
		t.Fatalf("the confirmation left %d child rows", n)
	}
	if h := r.header.Get("Access-Control-Allow-Origin"); h != "" {
		t.Errorf("a same-origin authorize carried CORS headers: %q", h)
	}
	// A request that would fail answers its error, not a confirmation.
	env.hostCall(t, "/v1/session/authorize", "", authorizeReq("no-such-"+uniq("app"), "st"), sameOrigin, cookie).
		wantError(t, http.StatusForbidden, "forbidden", "users.client_not_registered")

	// With confirm: the code, for a child of the cookie's session.
	_, code, state := env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "st"), sameOrigin, cookie).redirect(t)
	if state != "st" || code == "" {
		t.Fatalf("state %q code %q", state, code)
	}
	hr := env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).wantStatus(t, http.StatusOK)
	hr.wantNoHostCookie(t, "a delegated child's handoff")
	child := hr.tok(t)
	childRow := env.sessionRow(t, child.Session.UUID)
	if !childRow.ParentSessionID.Valid || childRow.ParentSessionID.Int64 != host.ID {
		t.Fatalf("child parent = %+v, want %d", childRow.ParentSessionID, host.ID)
	}
	if aud := claimsOf(t, child.access())["aud"]; !audContains(aud, c.slug) {
		t.Errorf("child aud %v, want %s", aud, c.slug)
	}

	// The cookie never yields a host access token: no route answers one for
	// it, and the session routes and business routes refuse it.
	for _, path := range []string{"/v1/session/switch", "/v1/session/fork", "/v1/session/step-up/password"} {
		env.withCookies(t, http.MethodPost, path, cookie).wantStatus(t, http.StatusUnauthorized)
	}
	env.withCookies(t, http.MethodGet, "/v1/session", cookie).wantStatus(t, http.StatusUnauthorized)
	env.withCookies(t, http.MethodGet, "/v1/me", cookie).wantStatus(t, http.StatusUnauthorized)
	env.withCookies(t, http.MethodGet, "/v1/probe", cookie).wantStatus(t, http.StatusUnauthorized)
	env.withCookies(t, http.MethodPost, "/v1/auth/token", cookie).wantStatus(t, http.StatusBadRequest)
}

func TestHostCookie_ResolvesOnlyALiveHostSession(t *testing.T) {
	c := env.seedClient(t, false)

	// Revoked (by another path than logout, which removes the reference).
	a, cookie := env.registerHost(t)
	env.exec(t, "revoke", `UPDATE mod_users.sessions SET revoked_at = now(), revoke_reason = 'admin' WHERE uuid = $1::uuid`, a.tk.Session.UUID)
	env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "s"), sameOrigin, cookie).wantError(t, http.StatusUnauthorized, "unauthenticated", "")

	// Expired.
	b, cookie := env.registerHost(t)
	env.exec(t, "expire", `UPDATE mod_users.sessions SET expires_at = now() - interval '1 second' WHERE uuid = $1::uuid`, b.tk.Session.UUID)
	env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "s"), sameOrigin, cookie).wantError(t, http.StatusUnauthorized, "unauthenticated", "")

	// A value never issued, or of the wrong shape.
	env.hostCall(t, "/v1/session/authorize", "", authorizeReq(c.slug, "s"), sameOrigin, strings.Repeat("A", 43)).wantError(t, http.StatusUnauthorized, "unauthenticated", "")
	env.hostCall(t, "/v1/session/authorize", "", authorizeReq(c.slug, "s"), sameOrigin, "short").wantError(t, http.StatusUnauthorized, "unauthenticated", "")

	// A delegated child or an impersonation never holds a reference: the
	// schema refuses one.
	d, _ := env.registerHost(t)
	child := env.delegate(t, d.tk.access(), c)
	party := env.seedParty(t, "Cookie Imp "+uniq("p"))
	admin := env.newImpAdmin(t, party)
	m := env.newMember(t, party)
	imp := env.startImp(t, admin.tok.access(), m.profUUID, "support").wantStatus(t, http.StatusCreated).tok(t)
	for name, sessionUUID := range map[string]string{"delegated": child.Session.UUID, "impersonation": imp.Session.UUID} {
		digest := sha256.Sum256([]byte(uniq("forged")))
		_, err := env.pool.Exec(context.Background(), `INSERT INTO mod_users.host_session_cookies (session_id, cookie_hash) VALUES ($1, $2)`,
			env.sessionID(t, sessionUUID), digest[:])
		if err == nil || !svc.IsSessionInvariantError(err) {
			t.Errorf("%s session: a host cookie reference was stored (err %v)", name, err)
		}
	}

	// A host session without the host's audience (a reference planted by
	// hand) goes through the bearer path's checks and is refused.
	other := uniq("hc-other-")
	env.seedApp(t, other, false)
	direct := env.loginRaw(t, d.Email, d.Password, map[string]string{"app": other}).wantStatus(t, http.StatusOK).tok(t)
	planted := strings.Repeat("B", 43)
	digest := sha256.Sum256([]byte(planted))
	env.exec(t, "plant", `INSERT INTO mod_users.host_session_cookies (session_id, cookie_hash) VALUES ($1, $2)`,
		env.sessionID(t, direct.Session.UUID), digest[:])
	env.hostCall(t, "/v1/session/authorize", "", authorizeReq(c.slug, "s"), sameOrigin, planted).
		wantError(t, http.StatusForbidden, "forbidden", "users.delegation_not_allowed")
}

func TestHostCookie_BearerTakesPrecedence(t *testing.T) {
	c := env.seedClient(t, false)
	a, cookieA := env.registerHost(t)
	b := env.register(t)

	// B's bearer with A's cookie: B's child, no confirmation even without
	// confirm.
	_, code, _ := env.hostCall(t, "/v1/session/authorize", b.tk.access(), authorizeReq(c.slug, "s"), sameOrigin, cookieA).redirect(t)
	tk := env.do(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code)).wantStatus(t, http.StatusOK).tok(t)
	if got := env.sessionRow(t, tk.Session.UUID).PrincipalID; got != env.principalID(t, b.Email) {
		t.Fatalf("the child belongs to principal %d, want B", got)
	}
	if n := env.childRows(t, a.tk.Session.UUID, c.id); n != 0 {
		t.Errorf("the cookie's session was delegated (%d children)", n)
	}
	// A bearer that fails verification never falls back to the cookie.
	env.hostCall(t, "/v1/session/authorize", "not-a-token", confirmReq(c.slug, "s"), sameOrigin, cookieA).
		wantError(t, http.StatusUnauthorized, "unauthenticated", "")
	env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "s"), map[string]string{"Sec-Fetch-Site": "same-origin", "Authorization": "Basic eDp5"}, cookieA).
		wantError(t, http.StatusUnauthorized, "unauthenticated", "")
	// Neither a bearer nor a cookie: no host session.
	env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "s"), sameOrigin).wantError(t, http.StatusUnauthorized, "unauthenticated", "")
	// Two host cookies resolve nothing.
	env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "s"), sameOrigin, cookieA, cookieA).
		wantError(t, http.StatusUnauthorized, "unauthenticated", "")
}

func TestHostCookie_RequestChecks(t *testing.T) {
	c := env.seedClient(t, false)
	a, cookie := env.registerHost(t)

	for name, headers := range map[string]map[string]string{
		"cross-site":          {"Sec-Fetch-Site": "cross-site"},
		"same-site sibling":   {"Sec-Fetch-Site": "same-site"},
		"foreign Origin":      {"Origin": "https://evil.example.test"},
		"null Origin":         {"Origin": "null"},
		"no fetch metadata":   {},
		"same-origin as form": {"Sec-Fetch-Site": "same-origin", "Content-Type": "application/x-www-form-urlencoded"},
	} {
		// Authorize, with the cookie and with a valid bearer alike.
		env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "s"), headers, cookie).wantError(t, http.StatusForbidden, "forbidden", "")
		env.hostCall(t, "/v1/session/authorize", a.tk.access(), authorizeReq(c.slug, "s"), headers).wantError(t, http.StatusForbidden, "forbidden", "")
		// A cookie-carrying logout ends nothing.
		r := env.hostCall(t, "/v1/session/logout", "", map[string]any{}, headers, cookie)
		if r.status != http.StatusForbidden {
			t.Fatalf("%s: cookie logout = %d, want 403", name, r.status)
		}
		r.wantNoHostCookie(t, name+" logout")
	}
	if n := env.childRows(t, a.tk.Session.UUID, c.id); n != 0 {
		t.Fatalf("refused calls created %d children", n)
	}
	if got := env.revokeReason(t, a.tk.Session.UUID); got != "" {
		t.Fatalf("a refused logout revoked the session (%s)", got)
	}
	// Without Sec-Fetch-Site the host's own Origin passes.
	env.hostCall(t, "/v1/session/authorize", "", authorizeReq(c.slug, "s"), map[string]string{"Origin": "http://gui.test"}, cookie).
		wantStatus(t, http.StatusOK)
	// A client SPA's logout carries no cookie: no request checks.
	child := env.delegate(t, a.tk.access(), c)
	env.hostCall(t, "/v1/session/logout", child.access(), map[string]any{}, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": c.origin}).
		wantStatus(t, http.StatusNoContent).wantNoHostCookie(t, "a client SPA's logout")
}

func TestHostCookie_Logout(t *testing.T) {
	c := env.seedClient(t, false)

	// Cookie only: ends the cookie's session and its children, clears the
	// cookie, removes the reference.
	a, cookie := env.registerHost(t)
	child := env.delegate(t, a.tk.access(), c)
	env.hostCall(t, "/v1/session/logout", "", map[string]any{}, sameOrigin, cookie).wantStatus(t, http.StatusNoContent).wantHostCookieCleared(t)
	if got := env.revokeReason(t, a.tk.Session.UUID); got != "logout" {
		t.Errorf("host session revoke_reason = %q, want logout", got)
	}
	if got := env.revokeReason(t, child.Session.UUID); got != "parent_revoked" {
		t.Errorf("child revoke_reason = %q, want parent_revoked", got)
	}
	if env.cookieDigestOf(t, a.tk.Session.UUID) != nil {
		t.Error("the reference survived logout")
	}
	env.hostCall(t, "/v1/session/authorize", "", confirmReq(c.slug, "s"), sameOrigin, cookie).wantError(t, http.StatusUnauthorized, "unauthenticated", "")
	env.hostCall(t, "/v1/session/logout", "", map[string]any{}, sameOrigin, cookie).wantError(t, http.StatusUnauthorized, "unauthenticated", "")

	// Bearer of the cookie's own session: cleared.
	b, cookieB := env.registerHost(t)
	env.hostCall(t, "/v1/session/logout", b.tk.access(), map[string]any{}, sameOrigin, cookieB).wantStatus(t, http.StatusNoContent).wantHostCookieCleared(t)

	// Bearer of another session: that session ends; the cookie and its
	// session are left alone.
	d, cookieD := env.registerHost(t)
	e := env.register(t)
	env.hostCall(t, "/v1/session/logout", e.tk.access(), map[string]any{}, sameOrigin, cookieD).wantStatus(t, http.StatusNoContent).wantNoHostCookie(t, "another session's logout")
	if got := env.revokeReason(t, e.tk.Session.UUID); got != "logout" {
		t.Errorf("bearer session revoke_reason = %q, want logout", got)
	}
	if got := env.revokeReason(t, d.tk.Session.UUID); got != "" {
		t.Errorf("the cookie's session was revoked (%s)", got)
	}
	env.hostCall(t, "/v1/session/authorize", "", authorizeReq(c.slug, "s"), sameOrigin, cookieD).wantStatus(t, http.StatusOK)

	// In-app (child) logout clears nothing and ends the child only.
	ch := env.delegate(t, d.tk.access(), c)
	env.do(t, http.MethodPost, "/v1/session/logout", ch.access(), nil).wantStatus(t, http.StatusNoContent).wantNoHostCookie(t, "an in-app logout")
	env.hostCall(t, "/v1/session/authorize", "", authorizeReq(c.slug, "s"), sameOrigin, cookieD).wantStatus(t, http.StatusOK)

	// Two host cookies: refused, nothing ends.
	env.hostCall(t, "/v1/session/logout", d.tk.access(), map[string]any{}, sameOrigin, cookieD, cookieD).wantError(t, http.StatusUnauthorized, "unauthenticated", "")
	if got := env.revokeReason(t, d.tk.Session.UUID); got != "" {
		t.Errorf("a two-cookie logout revoked the session (%s)", got)
	}
}

// Two hosts never share a cookie: the cookie is host-only (no Domain), so a
// browser sends it only to the hostname that set it, and each host runs on a
// hostname of its own (locally a distinct *.localhost name). A value one host
// issued resolves nothing at a host that did not issue it.
func TestHostCookie_HostScoping(t *testing.T) {
	c := env.seedClient(t, false)
	_, cookie := env.registerHost(t)
	r := env.hostSignIn(t, "/v1/auth/login", map[string]string{"email": env.register(t).Email, "password": testPassword}).
		wantStatus(t, http.StatusOK)
	cs := r.hostCookies()
	if len(cs) != 2 {
		t.Fatalf("host cookies = %v", r.header.Values("Set-Cookie"))
	}
	jar := newHostJar(t)
	jar.store("https://mfmanager.localhost:3200/v1/auth/login", cs)
	for url, want := range map[string]int{
		"https://mfmanager.localhost:3200/v1/session/authorize":  1,
		"https://mfmanager.localhost:3200/v1/session/logout":     1,
		"https://mfmanager.localhost:3200/v1/session/switch":     0,
		"https://mfmanager.localhost:3200/v1/me":                 0,
		"https://other-host.localhost:3300/v1/session/authorize": 0,
		"https://other-host.localhost:3300/v1/session/logout":    0,
		"https://app.mfmanager.localhost:3200/v1/session/logout": 0,
	} {
		if got := jar.count(url); got != want {
			t.Errorf("cookies sent to %s = %d, want %d", url, got, want)
		}
	}
	// Another host's sign-in overwrites nothing here: its Set-Cookie lands in
	// its own hostname's jar.
	jar.store("https://other-host.localhost:3300/v1/auth/login", []*http.Cookie{{
		Name: auth.HostCookieName, Value: strings.Repeat("C", 43), Path: "/v1/session/authorize", Secure: true, HttpOnly: true,
	}})
	if got := jar.value("https://mfmanager.localhost:3200/v1/session/authorize"); got != cs[0].Value {
		t.Errorf("another host's cookie overwrote this host's: %q", got)
	}
	// A value this host never issued (as another host's would be) resolves
	// nothing, while this host's own value does.
	env.hostCall(t, "/v1/session/authorize", "", authorizeReq(c.slug, "s"), sameOrigin, strings.Repeat("C", 43)).
		wantError(t, http.StatusUnauthorized, "unauthenticated", "")
	env.hostCall(t, "/v1/session/authorize", "", authorizeReq(c.slug, "s"), sameOrigin, cookie).wantStatus(t, http.StatusOK)
}

// hostJar is a browser cookie jar, which applies the cookie's host-only and
// Path scoping.
type hostJar struct {
	t   *testing.T
	jar *cookiejar.Jar
}

func newHostJar(t *testing.T) hostJar {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return hostJar{t: t, jar: jar}
}

func (j hostJar) url(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		j.t.Fatal(err)
	}
	return u
}

func (j hostJar) store(raw string, cs []*http.Cookie) { j.jar.SetCookies(j.url(raw), cs) }

func (j hostJar) count(raw string) int {
	n := 0
	for _, c := range j.jar.Cookies(j.url(raw)) {
		if c.Name == auth.HostCookieName {
			n++
		}
	}
	return n
}

func (j hostJar) value(raw string) string {
	for _, c := range j.jar.Cookies(j.url(raw)) {
		if c.Name == auth.HostCookieName {
			return c.Value
		}
	}
	return ""
}
