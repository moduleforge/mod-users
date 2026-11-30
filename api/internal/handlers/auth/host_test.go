package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/moduleforge/mod-users/api/internal/config"
)

var testRemoteHost = &config.RemoteHost{
	APIBaseURL:   "https://host.example.com",
	AuthorizeURL: "https://host.example.com/auth/authorize",
	ClientID:     "app-todo",
}

func hostRouter(t *testing.T, remote *config.RemoteHost) http.Handler {
	t.Helper()
	registry := config.ProviderRegistry{"google": config.Provider{ID: "google", DisplayName: "Google"}}
	h := New(nil, nil, nil, nil, nil, nil, nil, newTestOAuth(t, registry), nil, "http://gui.test", remote)
	r := chi.NewRouter()
	r.Route("/v1/auth", func(r chi.Router) { RegisterRoutes(r, h, newTestHandler(t, registry)) })
	return r
}

func TestHostDiscovery(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		remote *config.RemoteHost
		want   map[string]any
	}{
		{"local host mode", nil, map[string]any{"mode": "local"}},
		{"remote host mode", testRemoteHost, map[string]any{
			"mode":          "remote",
			"api_base_url":  "https://host.example.com",
			"authorize_url": "https://host.example.com/auth/authorize",
			"client_id":     "app-todo",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			hostRouter(t, tc.remote).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/auth/host", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
			if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			var got map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode %q: %v", rec.Body, err)
			}
			if len(got) != len(tc.want) {
				t.Errorf("body = %v, want exactly %v", got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Errorf("%s = %v, want %v", k, got[k], v)
				}
			}
		})
	}
}

func TestHostDiscoveryIsPublicAndReadOnly(t *testing.T) {
	t.Parallel()
	for _, remote := range []*config.RemoteHost{nil, testRemoteHost} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
			rec := httptest.NewRecorder()
			hostRouter(t, remote).ServeHTTP(rec, httptest.NewRequest(method, "/v1/auth/host", strings.NewReader(`{}`)))
			if rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
				t.Errorf("remote=%v %s /v1/auth/host = %d, want 404 or 405", remote != nil, method, rec.Code)
			}
		}
	}
}

// walkRoutes lists "METHOD /path" for every route mounted on r, sorted.
func walkRoutes(t *testing.T, r chi.Routes) []string {
	t.Helper()
	var got []string
	if err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		got = append(got, method+" "+route)
		return nil
	}); err != nil {
		t.Fatalf("walk: %v", err)
	}
	sort.Strings(got)
	return got
}

// authLocalRoutes is every route of the /v1/auth group in local host mode.
var authLocalRoutes = []string{
	"GET /host", "GET /providers",
	"POST /register", "POST /login", "POST /anonymous",
	"POST /email-code/request", "POST /email-code/verify",
	"POST /password-reset/request", "POST /password-reset/confirm",
	"POST /token", "POST /handoff",
	"GET /oidc/{provider}/start", "GET /oidc/{provider}/callback",
}

func TestRegisterRoutesLocalHostMode(t *testing.T) {
	t.Parallel()
	registry := config.ProviderRegistry{"google": config.Provider{ID: "google", DisplayName: "Google"}}
	h := New(nil, nil, nil, nil, nil, nil, nil, newTestOAuth(t, registry), nil, "http://gui.test", nil)
	r := chi.NewRouter()
	RegisterRoutes(r, h, newTestHandler(t, registry))

	got := walkRoutes(t, r)
	want := append([]string(nil), authLocalRoutes...)
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("routes:\n got %v\nwant %v", got, want)
	}
}

func TestRegisterRoutesRemoteHostMountsOnlyDiscovery(t *testing.T) {
	t.Parallel()
	router := hostRouter(t, testRemoteHost)

	r := chi.NewRouter()
	registry := config.ProviderRegistry{"google": config.Provider{ID: "google", DisplayName: "Google"}}
	RegisterRoutes(r, New(nil, nil, nil, nil, nil, nil, nil, newTestOAuth(t, registry), nil, "http://gui.test", testRemoteHost), newTestHandler(t, registry))
	if got := walkRoutes(t, r); strings.Join(got, "\n") != "GET /host" {
		t.Fatalf("remote routes = %v, want only GET /host", got)
	}

	// Every other path answers 404, including the ones a local host serves.
	for _, route := range authLocalRoutes {
		if route == "GET /host" {
			continue
		}
		method, path, _ := strings.Cut(route, " ")
		path = strings.NewReplacer("{provider}", "google").Replace(path)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, "/v1/auth"+path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404 on a client app", route, rec.Code)
		}
	}
}
