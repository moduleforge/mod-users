package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/moduleforge/mod-users/api/internal/config"
)

const (
	registeredOrigin = "https://todo.apps.example.com"
	staticOrigin     = "https://admin.example.com"
	hostOrigin       = "https://host.example.com"
)

// stubOrigins is a client-origin registry: the origins it holds, and the
// number of lookups it answered.
type stubOrigins struct {
	origins map[string]bool
	err     error
	calls   int
}

func (s *stubOrigins) lookup(_ context.Context, origin string) (bool, error) {
	s.calls++
	return s.origins[origin], s.err
}

// newHostRouter builds the router New produces for an authorization host with
// the client-origin registry reg and CORS_ORIGINS corsOrigins, with the token,
// handoff, session, authorize and one non-session route mounted.
func newHostRouter(mode config.DeployMode, corsOrigins string, reg *stubOrigins) *chi.Mux {
	cfg := &config.Config{
		DeployMode: mode,
		Server:     config.ServerConfig{Addr: ":0", CORSOrigins: corsOrigins},
	}
	if reg != nil {
		cfg.SetClientOriginLookup(reg.lookup)
	}
	_, r := New(cfg)
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	r.Post("/v1/auth/token", ok)
	r.Post("/v1/auth/handoff", ok)
	r.Post("/v1/auth/login", ok)
	r.Route("/v1/session", func(r chi.Router) {
		r.Get("/", ok)
		r.Post("/logout", ok)
		r.Post("/fork", ok)
		r.Post("/authorize", ok)
	})
	r.Get("/v1/me", ok)
	return r
}

func corsRequest(r http.Handler, method, path, origin string, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func preflight(r http.Handler, path, origin string) *httptest.ResponseRecorder {
	return corsRequest(r, http.MethodOptions, path, origin, map[string]string{
		"Access-Control-Request-Method":  http.MethodPost,
		"Access-Control-Request-Headers": "authorization, content-type",
	})
}

func registry() *stubOrigins {
	return &stubOrigins{origins: map[string]bool{registeredOrigin: true}}
}

func hasVaryOrigin(h http.Header) bool {
	for _, v := range h.Values("Vary") {
		for _, part := range strings.Split(v, ",") {
			if strings.TrimSpace(part) == "Origin" {
				return true
			}
		}
	}
	return false
}

// A registered client origin gets CORS on each of the three route groups:
// its exact origin, no credentials, Vary: Origin.
func TestClientOriginCORS_AllowedOnTokenHandoffAndSessionRoutes(t *testing.T) {
	for _, mode := range []config.DeployMode{config.DeployModeK8s, config.DeployModeLocal} {
		r := newHostRouter(mode, staticOrigin, registry())
		for _, rt := range []struct{ method, path string }{
			{http.MethodPost, "/v1/auth/token"},
			{http.MethodPost, "/v1/auth/handoff"},
			{http.MethodGet, "/v1/session"},
			{http.MethodPost, "/v1/session/logout"},
			{http.MethodPost, "/v1/session/fork"},
		} {
			rec := corsRequest(r, rt.method, rt.path, registeredOrigin, nil)
			if rec.Code != http.StatusOK {
				t.Errorf("%s %s %s: status %d", mode, rt.method, rt.path, rec.Code)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != registeredOrigin {
				t.Errorf("%s %s %s: ACAO = %q, want %q", mode, rt.method, rt.path, got, registeredOrigin)
			}
			if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
				t.Errorf("%s %s %s: ACAC = %q, want none", mode, rt.method, rt.path, got)
			}
			if !hasVaryOrigin(rec.Header()) {
				t.Errorf("%s %s %s: Vary = %v, want Origin", mode, rt.method, rt.path, rec.Header().Values("Vary"))
			}
			// The SPA can read a rate-limit refusal's delay.
			if got := rec.Header().Get("Access-Control-Expose-Headers"); !strings.Contains(got, "Retry-After") {
				t.Errorf("%s %s %s: Expose-Headers = %q, want Retry-After", mode, rt.method, rt.path, got)
			}
		}
	}
}

// The preflight of a registered client origin is answered with that origin,
// the routes' methods and headers, and no credentials.
func TestClientOriginCORS_PreflightShape(t *testing.T) {
	r := newHostRouter(config.DeployModeK8s, "", registry())
	for _, path := range []string{"/v1/auth/token", "/v1/auth/handoff", "/v1/session/logout"} {
		rec := preflight(r, path, registeredOrigin)
		h := rec.Header()
		if rec.Code != http.StatusOK {
			t.Errorf("%s: preflight status %d", path, rec.Code)
		}
		if got := h.Get("Access-Control-Allow-Origin"); got != registeredOrigin {
			t.Errorf("%s: ACAO = %q", path, got)
		}
		if got := h.Get("Access-Control-Allow-Methods"); got != http.MethodPost {
			t.Errorf("%s: Allow-Methods = %q, want POST", path, got)
		}
		allowHeaders := strings.ToLower(h.Get("Access-Control-Allow-Headers"))
		if !strings.Contains(allowHeaders, "authorization") || !strings.Contains(allowHeaders, "content-type") {
			t.Errorf("%s: Allow-Headers = %q, want authorization and content-type", path, allowHeaders)
		}
		if got := h.Get("Access-Control-Allow-Credentials"); got != "" {
			t.Errorf("%s: ACAC = %q, want none", path, got)
		}
		if !hasVaryOrigin(h) {
			t.Errorf("%s: Vary = %v, want Origin", path, h.Values("Vary"))
		}
	}
	// A header the routes do not use is not allowed.
	rec := corsRequest(r, http.MethodOptions, "/v1/session/logout", registeredOrigin, map[string]string{
		"Access-Control-Request-Method":  http.MethodPost,
		"Access-Control-Request-Headers": "x-setup-token",
	})
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("preflight with X-Setup-Token: ACAO = %q, want none", got)
	}
}

// An unregistered origin on the client-origin routes falls to the static
// policy: nothing in a non-local mode with an empty CORS_ORIGINS.
func TestClientOriginCORS_UnregisteredOriginRejected(t *testing.T) {
	reg := registry()
	r := newHostRouter(config.DeployModeK8s, "", reg)
	for _, path := range []string{"/v1/auth/token", "/v1/session/logout"} {
		if got := corsRequest(r, http.MethodPost, path, "https://evil.example.com", nil).Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("%s: ACAO = %q, want none", path, got)
		}
		if got := preflight(r, path, "https://evil.example.com").Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("%s preflight: ACAO = %q, want none", path, got)
		}
	}
	// A statically allowed origin keeps the static policy there, credentials
	// included.
	r = newHostRouter(config.DeployModeK8s, staticOrigin, registry())
	rec := corsRequest(r, http.MethodPost, "/v1/session/logout", staticOrigin, nil)
	if rec.Header().Get("Access-Control-Allow-Origin") != staticOrigin || rec.Header().Get("Access-Control-Allow-Credentials") != "true" {
		t.Errorf("static origin on a session route: headers %v, want the static policy", rec.Header())
	}
}

// A registered client origin gets no CORS headers on any other route, even
// where the static policy (here the local wildcard, or an explicit list naming
// it) would allow it; authorize is not a client-origin route.
func TestClientOriginCORS_RegisteredOriginOnOtherRoutes(t *testing.T) {
	for _, tc := range []struct {
		mode    config.DeployMode
		origins string
	}{
		{config.DeployModeLocal, ""},
		{config.DeployModeK8s, registeredOrigin + "," + staticOrigin},
		{config.DeployModeK8s, ""},
	} {
		r := newHostRouter(tc.mode, tc.origins, registry())
		for _, rt := range []struct{ method, path string }{
			{http.MethodGet, "/v1/me"},
			{http.MethodPost, "/v1/auth/login"},
			{http.MethodPost, "/v1/session/authorize"},
		} {
			rec := corsRequest(r, rt.method, rt.path, registeredOrigin, nil)
			for _, h := range []string{"Access-Control-Allow-Origin", "Access-Control-Allow-Credentials"} {
				if got := rec.Header().Get(h); got != "" {
					t.Errorf("%s %q %s: %s = %q, want none", tc.mode, tc.origins, rt.path, h, got)
				}
			}
			if got := preflight(r, rt.path, registeredOrigin).Header().Get("Access-Control-Allow-Origin"); got != "" {
				t.Errorf("%s %q %s preflight: ACAO = %q, want none", tc.mode, tc.origins, rt.path, got)
			}
		}
		// Other origins keep the static policy on those routes.
		if tc.mode == config.DeployModeLocal {
			if got := corsRequest(r, http.MethodGet, "/v1/me", "https://other.example.com", nil).Header().Get("Access-Control-Allow-Origin"); got != "*" {
				t.Errorf("local wildcard for an unregistered origin: ACAO = %q, want *", got)
			}
		}
	}
}

// A registered client origin never receives Access-Control-Allow-Credentials,
// on any route, while the static allow-list keeps it for its own origins.
func TestClientOriginCORS_NeverCredentials(t *testing.T) {
	r := newHostRouter(config.DeployModeK8s, registeredOrigin+","+staticOrigin, registry())
	for _, path := range []string{"/v1/auth/token", "/v1/auth/handoff", "/v1/session/logout", "/v1/session/authorize", "/v1/auth/login"} {
		if got := corsRequest(r, http.MethodPost, path, registeredOrigin, nil).Header().Get("Access-Control-Allow-Credentials"); got != "" {
			t.Errorf("%s: ACAC = %q, want none", path, got)
		}
		if got := preflight(r, path, registeredOrigin).Header().Get("Access-Control-Allow-Credentials"); got != "" {
			t.Errorf("%s preflight: ACAC = %q, want none", path, got)
		}
	}
	if got := corsRequest(r, http.MethodPost, "/v1/auth/login", staticOrigin, nil).Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Errorf("static allow-list origin: ACAC = %q, want true (static policy unchanged)", got)
	}
	// The dynamic options themselves never allow credentials.
	if clientOriginCORSOptions().AllowCredentials {
		t.Error("clientOriginCORSOptions allows credentials")
	}
}

// The host GUI's own requests to authorize and logout are same-origin: they
// carry no CORS headers and need none, and the registry is not consulted.
func TestClientOriginCORS_SameOriginNeedsNoCORS(t *testing.T) {
	reg := registry()
	r := newHostRouter(config.DeployModeK8s, "", reg)
	for _, path := range []string{"/v1/session/authorize", "/v1/session/logout"} {
		for name, hdr := range map[string]map[string]string{
			"no Origin":                   nil,
			"Sec-Fetch-Site: same-origin": {"Sec-Fetch-Site": "same-origin"},
		} {
			origin := ""
			if hdr != nil {
				origin = hostOrigin
			}
			rec := corsRequest(r, http.MethodPost, path, origin, hdr)
			if rec.Code != http.StatusOK {
				t.Errorf("%s %s: status %d", path, name, rec.Code)
			}
			for k := range rec.Header() {
				if strings.HasPrefix(k, "Access-Control-") {
					t.Errorf("%s %s: CORS header %s on a same-origin request", path, name, k)
				}
			}
		}
	}
	if reg.calls != 0 {
		t.Errorf("same-origin requests made %d registry lookups, want none", reg.calls)
	}
}

// The registry is consulted only when its answer changes the outcome, and a
// lookup failure serves the request with no CORS headers.
func TestClientOriginCORS_LookupScopeAndFailure(t *testing.T) {
	reg := registry()
	r := newHostRouter(config.DeployModeK8s, staticOrigin, reg)
	corsRequest(r, http.MethodGet, "/v1/me", "https://evil.example.com", nil)
	corsRequest(r, http.MethodPost, "/v1/session/logout", "null", nil)
	corsRequest(r, http.MethodPost, "/v1/session/logout", "HTTPS://TODO.APPS.EXAMPLE.COM", nil)
	if reg.calls != 0 {
		t.Errorf("lookups = %d, want none (static policy denies; malformed origins are never registered)", reg.calls)
	}
	corsRequest(r, http.MethodPost, "/v1/session/logout", "https://evil.example.com", nil)
	if reg.calls != 1 {
		t.Errorf("lookups = %d, want 1 for a cross-origin request on a client-origin route", reg.calls)
	}

	failing := &stubOrigins{err: errors.New("db down")}
	r = newHostRouter(config.DeployModeK8s, staticOrigin, failing)
	rec := corsRequest(r, http.MethodPost, "/v1/session/logout", staticOrigin, nil)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("lookup failure: ACAO = %q, want none (fail closed)", got)
	}
}

// Without a lookup, and in remote host mode (a client app), the dynamic
// policy is off and only the static policy applies.
func TestClientOriginCORS_OffWithoutLookup(t *testing.T) {
	r := newHostRouter(config.DeployModeK8s, "", nil)
	if got := corsRequest(r, http.MethodPost, "/v1/session/logout", registeredOrigin, nil).Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("no lookup: ACAO = %q, want none", got)
	}
}

func TestClientOriginRoute(t *testing.T) {
	for path, want := range map[string]bool{
		"/v1/auth/token": true, "/v1/auth/handoff": true, "/v1/session": true, "/v1/session/": true,
		"/v1/session/logout": true, "/v1/session/step-up/password": true, "/v1/session/switch": true,
		"/v1/session/authorize": false, "/v1/session/authorize/x": false, "/v1/auth/login": false,
		"/v1/me": false, "/v1/sessions": false, "/v1/auth/token/x": false,
	} {
		if got := clientOriginRoute(path); got != want {
			t.Errorf("clientOriginRoute(%q) = %v, want %v", path, got, want)
		}
	}
}
