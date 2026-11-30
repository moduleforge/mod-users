package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/moduleforge/mod-users/api/internal/auth"
	"github.com/moduleforge/mod-users/api/internal/config"
)

var remoteTestHost = &config.RemoteHost{
	APIBaseURL:   "https://host.example.com",
	AuthorizeURL: "https://host.example.com/auth/authorize",
	ClientID:     "app-todo",
}

func walked(t *testing.T, r chi.Routes) []string {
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

func newRemoteAwareConfirmer(t *testing.T, remote *config.RemoteHost) *OIDCConfigHandler {
	t.Helper()
	return NewOIDCConfigHandler(OIDCConfigDeps{
		Queries:      erroringQuerier{},
		OAuth:        newEmptyOAuth(t),
		EnvRegistry:  config.ProviderRegistry{},
		TokenDisplay: config.TokenDisplayBoth,
		Remote:       remote,
	})
}

func TestRegisterImpersonationRoutesRemoteHostMountsNothing(t *testing.T) {
	t.Parallel()
	r := chi.NewRouter()
	RegisterImpersonationRoutes(r, NewImpersonationHandler(nil, remoteTestHost))
	if got := walked(t, r); len(got) != 0 {
		t.Fatalf("routes on a client app = %v, want none", got)
	}
	for _, rt := range []struct{ method, path string }{
		{http.MethodPost, "/"}, {http.MethodPost, "/current/renew"}, {http.MethodDelete, "/current"},
	} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(rt.method, rt.path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", rt.method, rt.path, rec.Code)
		}
	}
}

func TestRegisterOIDCConfigRoutesByHostMode(t *testing.T) {
	t.Parallel()
	local := []string{
		"GET /status", "POST /confirm", "GET /saved", "POST /providers",
		"GET /providers/{id}", "PUT /providers/{id}", "DELETE /providers/{id}", "GET /setup-token",
	}
	cases := []struct {
		name   string
		remote *config.RemoteHost
		want   []string
	}{
		{"local host mode", nil, local},
		{"remote host mode", remoteTestHost, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := chi.NewRouter()
			RegisterOIDCConfigRoutes(r, newRemoteAwareConfirmer(t, tc.remote), &ProvidersHandler{})
			got := walked(t, r)
			want := append([]string(nil), tc.want...)
			sort.Strings(want)
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("routes:\n got %v\nwant %v", got, want)
			}
			if tc.remote != nil {
				for _, route := range local {
					method, path, _ := strings.Cut(route, " ")
					path = strings.Replace(path, "{id}", "google", 1)
					rec := httptest.NewRecorder()
					r.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(`{}`)))
					if rec.Code != http.StatusNotFound {
						t.Errorf("%s = %d, want 404 on a client app", route, rec.Code)
					}
				}
			}
		})
	}
}

func TestRegisterBootstrapRoutesByHostMode(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		remote *config.RemoteHost
		want   []string
	}{
		{"local host mode", nil, []string{"GET /status", "POST /"}},
		{"remote host mode", remoteTestHost, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := chi.NewRouter()
			RegisterBootstrapRoutes(r, NewBootstrapHandler(nil, newRemoteAwareConfirmer(t, tc.remote)))
			got := walked(t, r)
			want := append([]string(nil), tc.want...)
			sort.Strings(want)
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("routes:\n got %v\nwant %v", got, want)
			}
		})
	}
}

// A client app mints no setup token and touches no table: the querier fails
// every call, so any database access would surface as an error.
func TestEnsureSetupTokenIsANoOpOnAClientApp(t *testing.T) {
	t.Parallel()
	h := newRemoteAwareConfirmer(t, remoteTestHost)
	plain, err := h.EnsureSetupToken(context.Background())
	if err != nil || plain != "" {
		t.Fatalf("EnsureSetupToken = (%q, %v), want (\"\", nil)", plain, err)
	}
}

// requireOIDCConfirmed passes every request through on a client app, even on
// an unconfirmed deployment, without reading the boot state.
func TestRequireOIDCConfirmedPassesThroughOnAClientApp(t *testing.T) {
	t.Parallel()
	unconfirmed := func() config.BootState { return config.BootStateNoEnvNoFlag }
	reached := 0
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached++
		w.WriteHeader(http.StatusOK)
	})

	rec := httptest.NewRecorder()
	auth.RequireOIDCConfirmed(unconfirmed, nil)(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/me", nil))
	if rec.Code != http.StatusServiceUnavailable || reached != 0 {
		t.Fatalf("local host mode, unconfirmed: status %d reached %d, want 503 and 0", rec.Code, reached)
	}

	called := false
	statusFn := func() config.BootState { called = true; return config.BootStateNoEnvNoFlag }
	rec = httptest.NewRecorder()
	auth.RequireOIDCConfirmed(statusFn, remoteTestHost)(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/me", nil))
	if rec.Code != http.StatusOK || reached != 1 {
		t.Fatalf("remote host mode, unconfirmed: status %d reached %d, want 200 and 1", rec.Code, reached)
	}
	if called {
		t.Error("the boot state was read on a client app")
	}
}
