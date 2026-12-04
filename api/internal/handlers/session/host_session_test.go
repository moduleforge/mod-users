package session

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	localauth "github.com/moduleforge/mod-users/api/internal/auth"
	"github.com/moduleforge/mod-users/api/internal/config"
	svc "github.com/moduleforge/mod-users/api/internal/service"
)

const testHostOrigin = "https://host.example.test"

func TestPassesHostRequestChecks(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		headers map[string][]string
		want    bool
	}{
		"same-origin":                     {map[string][]string{"Sec-Fetch-Site": {"same-origin"}, "Content-Type": {"application/json"}}, true},
		"same-origin json with charset":   {map[string][]string{"Sec-Fetch-Site": {"same-origin"}, "Content-Type": {"application/json; charset=utf-8"}}, true},
		"same-site sibling":               {map[string][]string{"Sec-Fetch-Site": {"same-site"}, "Content-Type": {"application/json"}}, false},
		"cross-site":                      {map[string][]string{"Sec-Fetch-Site": {"cross-site"}, "Content-Type": {"application/json"}}, false},
		"user-initiated (none)":           {map[string][]string{"Sec-Fetch-Site": {"none"}, "Content-Type": {"application/json"}}, false},
		"present but empty":               {map[string][]string{"Sec-Fetch-Site": {""}, "Origin": {testHostOrigin}, "Content-Type": {"application/json"}}, false},
		"repeated Sec-Fetch-Site":         {map[string][]string{"Sec-Fetch-Site": {"same-origin", "same-origin"}, "Content-Type": {"application/json"}}, false},
		"same-origin wins over Origin":    {map[string][]string{"Sec-Fetch-Site": {"same-origin"}, "Origin": {"https://evil.example"}, "Content-Type": {"application/json"}}, true},
		"absent, host Origin":             {map[string][]string{"Origin": {testHostOrigin}, "Content-Type": {"application/json"}}, true},
		"absent, foreign Origin":          {map[string][]string{"Origin": {"https://app.example.test"}, "Content-Type": {"application/json"}}, false},
		"absent, other port on host name": {map[string][]string{"Origin": {testHostOrigin + ":8443"}, "Content-Type": {"application/json"}}, false},
		"absent, null Origin":             {map[string][]string{"Origin": {"null"}, "Content-Type": {"application/json"}}, false},
		"absent, no Origin":               {map[string][]string{"Content-Type": {"application/json"}}, false},
		"form content type":               {map[string][]string{"Sec-Fetch-Site": {"same-origin"}, "Content-Type": {"application/x-www-form-urlencoded"}}, false},
		"text/plain content type":         {map[string][]string{"Sec-Fetch-Site": {"same-origin"}, "Content-Type": {"text/plain"}}, false},
		"no content type":                 {map[string][]string{"Sec-Fetch-Site": {"same-origin"}}, false},
	} {
		r := httptest.NewRequest(http.MethodPost, "/authorize", nil)
		for k, vs := range tc.headers {
			for _, v := range vs {
				r.Header.Add(k, v)
			}
		}
		if got := localauth.PassesHostRequestChecks(r, testHostOrigin); got != tc.want {
			t.Errorf("%s: passes = %v, want %v", name, got, tc.want)
		}
	}
	// Without a known host origin the Origin fallback refuses.
	r := httptest.NewRequest(http.MethodPost, "/authorize", nil)
	r.Header.Set("Origin", testHostOrigin)
	r.Header.Set("Content-Type", "application/json")
	if localauth.PassesHostRequestChecks(r, "") {
		t.Error("an unknown host origin accepted the Origin fallback")
	}
}

// gateRouter mounts the session routes over a service without a database: a
// request that gets past the gate and the request shape reaches it and fails
// (500), so the gate's own answers are distinguishable.
func gateRouter() http.Handler {
	sessions := svc.NewSessionService(nil, nil, nil, nil, nil, nil, nil, svc.SessionConfig{
		AuthorizeRateLimit: 100, HostOrigin: testHostOrigin,
	})
	r := chi.NewRouter()
	RegisterSessionRoutes(r, NewSessionHandler(sessions, nil, nil), nil)
	return r
}

type gateReq struct {
	path     string
	site     string // Sec-Fetch-Site; "" omits it
	ct       string
	bearer   bool // an Identity installed as the bearer middleware would
	cookies  []string
	identity *localauth.Identity
}

func (g gateReq) do(h http.Handler) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, g.path, strings.NewReader(authorizeBody(nil)))
	if g.site != "" {
		req.Header.Set("Sec-Fetch-Site", g.site)
	}
	if g.ct != "" {
		req.Header.Set("Content-Type", g.ct)
	}
	for _, c := range g.cookies {
		req.Header.Add("Cookie", localauth.HostCookieName+"="+c)
	}
	if g.bearer {
		req = req.WithContext(localauth.WithIdentity(req.Context(), hostIdentity()))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// malformedCookie is a host cookie value of the wrong shape: it resolves no
// session without a lookup.
const malformedCookie = "not-a-host-cookie"

func TestHostSessionGate(t *testing.T) {
	t.Parallel()
	h := gateRouter()
	const json = "application/json"
	for name, tc := range map[string]struct {
		req  gateReq
		want int
		code string
	}{
		// The request checks run on every authorize request, before any
		// authentication: a valid bearer or a cookie does not bypass them.
		"authorize cross-site with a bearer":         {gateReq{path: "/authorize", site: "cross-site", ct: json, bearer: true}, http.StatusForbidden, "forbidden"},
		"authorize same-site with a bearer":          {gateReq{path: "/authorize", site: "same-site", ct: json, bearer: true}, http.StatusForbidden, "forbidden"},
		"authorize form post with a bearer":          {gateReq{path: "/authorize", site: "same-origin", ct: "text/plain", bearer: true}, http.StatusForbidden, "forbidden"},
		"authorize cross-site with a cookie":         {gateReq{path: "/authorize", site: "cross-site", ct: json, cookies: []string{malformedCookie}}, http.StatusForbidden, "forbidden"},
		"authorize with no fetch metadata or Origin": {gateReq{path: "/authorize", ct: json, bearer: true}, http.StatusForbidden, "forbidden"},
		"authorize cross-site, nothing else":         {gateReq{path: "/authorize", site: "cross-site", ct: json}, http.StatusForbidden, "forbidden"},
		// Past the checks: two host cookies are refused unresolved, and a
		// cookie that resolves no live session is 401.
		"authorize with two cookies":     {gateReq{path: "/authorize", site: "same-origin", ct: json, cookies: []string{malformedCookie, malformedCookie}}, http.StatusUnauthorized, "unauthenticated"},
		"authorize with a dead cookie":   {gateReq{path: "/authorize", site: "same-origin", ct: json, cookies: []string{malformedCookie}}, http.StatusUnauthorized, "unauthenticated"},
		"authorize with neither":         {gateReq{path: "/authorize", site: "same-origin", ct: json}, http.StatusUnauthorized, "unauthenticated"},
		"authorize bearer beats cookies": {gateReq{path: "/authorize", site: "same-origin", ct: json, bearer: true, cookies: []string{malformedCookie, malformedCookie}}, http.StatusInternalServerError, ""},
		// Logout: the checks apply only to a request carrying the cookie.
		"logout cross-site with a cookie":         {gateReq{path: "/logout", site: "cross-site", ct: json, bearer: true, cookies: []string{malformedCookie}}, http.StatusForbidden, "forbidden"},
		"logout cookie with a text body":          {gateReq{path: "/logout", site: "same-origin", ct: "text/plain", cookies: []string{malformedCookie}}, http.StatusForbidden, "forbidden"},
		"logout with a dead cookie":               {gateReq{path: "/logout", site: "same-origin", ct: json, cookies: []string{malformedCookie}}, http.StatusUnauthorized, "unauthenticated"},
		"logout bearer with two cookies":          {gateReq{path: "/logout", site: "same-origin", ct: json, bearer: true, cookies: []string{malformedCookie, malformedCookie}}, http.StatusUnauthorized, "unauthenticated"},
		"logout cross-site bearer without cookie": {gateReq{path: "/logout", site: "cross-site", bearer: true}, http.StatusInternalServerError, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := tc.req.do(h)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
			if tc.code != "" && !strings.Contains(rec.Body.String(), `"code":"`+tc.code+`"`) {
				t.Errorf("body = %s, want error code %q", rec.Body, tc.code)
			}
			if strings.Contains(rec.Body.String(), "redirect_url") {
				t.Errorf("a refusal carried a redirect_url: %s", rec.Body)
			}
			if tc.req.path == "/authorize" && rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
			}
			if got := rec.Result().Header.Values("Set-Cookie"); len(got) != 0 {
				t.Errorf("a refusal set a cookie: %v", got)
			}
		})
	}
}

// The other session routes never read the host cookie: without a bearer they
// are refused whatever cookie the request carries.
func TestOtherSessionRoutesIgnoreTheHostCookie(t *testing.T) {
	t.Parallel()
	h := gateRouter()
	for _, path := range []string{"/switch", "/fork", "/step-up/password", "/step-up/email-code/request", "/step-up/email-code/verify"} {
		rec := gateReq{path: path, site: "same-origin", ct: "application/json", cookies: []string{malformedCookie}}.do(h)
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("%s with only a host cookie = %d, want the no-identity refusal (500)", path, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Add("Cookie", localauth.HostCookieName+"="+malformedCookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("GET / with only a host cookie = %d, want the no-identity refusal (500)", rec.Code)
	}
}

// bearerGateRouter mounts the session routes with a real authenticator whose
// verifier trusts only the returned signer's key.
func bearerGateRouter(t *testing.T) (http.Handler, *localauth.Signer) {
	t.Helper()
	signer, verifier := testKeys(t)
	sessions := svc.NewSessionService(nil, nil, nil, nil, nil, nil, nil, svc.SessionConfig{
		AuthorizeRateLimit: 100, HostOrigin: testHostOrigin,
	})
	authn := localauth.NewAuthenticator(nil, verifier, config.AuthConfig{DefaultAudience: "mod-users"})
	r := chi.NewRouter()
	RegisterSessionRoutes(r, NewSessionHandler(sessions, nil, authn), nil)
	return r, signer
}

func testKeys(t *testing.T) (*localauth.Signer, *localauth.Verifier) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	lc := config.LocalAuthConfig{JWTSigningKey: priv, JWTSigningKID: "k1", LocalIssuer: "users-module-test"}
	s, err := localauth.NewSigner(lc)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	v, err := localauth.NewLocalVerifier(context.Background(), lc)
	if err != nil {
		t.Fatalf("NewLocalVerifier: %v", err)
	}
	return s, v
}

// A bearer that fails verification is 401 unauthenticated on authorize, with
// no details, and keeps the shared codes on logout; the request checks still
// refuse first with 403.
func TestHostSessionGate_BearerVerificationFailure(t *testing.T) {
	t.Parallel()
	h, _ := bearerGateRouter(t)
	otherSigner, _ := testKeys(t)
	foreign, _, err := localauth.IssueSessionToken(otherSigner, localauth.SessionTokenParams{
		Issuer: "users-module-test", Audience: "mod-users", TTL: time.Hour,
		PrincipalUUID: uuid.New(), SessionUUID: uuid.New(), ProfileUUID: uuid.New(),
		ACR: 1, AMR: []string{"pwd"}, AuthTime: time.Now(), SessionExpiresAt: time.Now().Add(time.Hour),
	}, time.Now())
	if err != nil {
		t.Fatalf("IssueSessionToken: %v", err)
	}
	for name, authz := range map[string]string{
		"malformed header":     "Basic eDp5",
		"bare scheme":          "Bearer",
		"garbage token":        "Bearer not-a-token",
		"token of another key": "Bearer " + foreign,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			post := func(path, site string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(authorizeBody(nil)))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Sec-Fetch-Site", site)
				req.Header.Set("Authorization", authz)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				return rec
			}
			rec := post("/authorize", "same-origin")
			if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"code":"unauthenticated"`) {
				t.Errorf("authorize = %d %s, want 401 unauthenticated", rec.Code, rec.Body)
			}
			if strings.Contains(rec.Body.String(), "details") {
				t.Errorf("authorize refusal carried details: %s", rec.Body)
			}
			rec = post("/logout", "same-origin")
			if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"code":"unauthorized"`) {
				t.Errorf("logout = %d %s, want 401 unauthorized", rec.Code, rec.Body)
			}
			rec = post("/authorize", "cross-site")
			if rec.Code != http.StatusForbidden {
				t.Errorf("authorize failing the request checks = %d, want 403", rec.Code)
			}
		})
	}
}
