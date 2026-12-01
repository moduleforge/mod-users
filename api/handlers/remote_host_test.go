package handlers_test

// A client app of a remote authorization host is selected only by the remote
// host the handlers are constructed with, so the facade registrars a generated
// composition root calls (with unchanged call sites) mount a different route
// set per mode.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	pubauth "github.com/moduleforge/mod-users/api/auth"
	pubconfig "github.com/moduleforge/mod-users/api/config"
	"github.com/moduleforge/mod-users/api/handlers"
	"github.com/moduleforge/mod-users/api/handlers/authhandlers"
	inner "github.com/moduleforge/mod-users/api/internal/handlers"
	db "github.com/moduleforge/mod-users/model/db"
)

func routesOf(t *testing.T, r chi.Routes) []string {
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

func TestFacadeRegistrarsByHostMode(t *testing.T) {
	t.Parallel()
	remote := &pubconfig.RemoteHost{
		APIBaseURL:   "https://host.example.com",
		AuthorizeURL: "https://host.example.com/auth/authorize",
		ClientID:     "app-todo",
	}

	meRoutes := func(h *pubconfig.RemoteHost) []string {
		r := chi.NewRouter()
		handlers.RegisterMeRoutes(r, handlers.NewMeHandler(nil, nil, h), stubStarter{})
		return routesOf(t, r)
	}
	sessionRoutes := func(h *pubconfig.RemoteHost) []string {
		r := chi.NewRouter()
		handlers.RegisterSessionRoutes(r, handlers.NewSessionHandler(nil, h, nil), stubStarter{})
		return routesOf(t, r)
	}
	impersonationRoutes := func(h *pubconfig.RemoteHost) []string {
		r := chi.NewRouter()
		handlers.RegisterImpersonationRoutes(r, handlers.NewImpersonationHandler(nil, h))
		return routesOf(t, r)
	}
	authRoutes := func(h *pubconfig.RemoteHost) []string {
		r := chi.NewRouter()
		authhandlers.RegisterRoutes(r, authhandlers.New(nil, nil, nil, nil, nil, nil, nil, nil, nil, "http://gui.test", h), nil)
		return routesOf(t, r)
	}

	if got := meRoutes(remote); strings.Join(got, "|") != "GET /|GET /credentials|GET /identifiers" {
		t.Errorf("remote /v1/me routes = %v", got)
	}
	if got := meRoutes(nil); len(got) != 21 || !contains(got, "POST /credentials/oidc/{provider}/start") {
		t.Errorf("local /v1/me routes = %d: %v", len(got), got)
	}
	if got := sessionRoutes(remote); len(got) != 0 {
		t.Errorf("remote /v1/session routes = %v, want none", got)
	}
	if got := sessionRoutes(nil); len(got) != 9 || !contains(got, "POST /step-up/oidc/{provider}/start") || !contains(got, "POST /authorize") {
		t.Errorf("local /v1/session routes = %d: %v", len(got), got)
	}
	if got := impersonationRoutes(remote); len(got) != 0 {
		t.Errorf("remote /v1/impersonations routes = %v, want none", got)
	}
	if got := impersonationRoutes(nil); len(got) != 3 {
		t.Errorf("local /v1/impersonations routes = %v", got)
	}
	if got := authRoutes(remote); strings.Join(got, "|") != "GET /host" {
		t.Errorf("remote /v1/auth routes = %v, want only GET /host", got)
	}
	if got := authRoutes(nil); len(got) != 11 || !contains(got, "GET /host") {
		t.Errorf("local /v1/auth routes = %d: %v", len(got), got)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// A client app mints and prints no setup token and fails no boot, in any
// token display mode, and reads no table beyond what RefreshState read.
func TestEnsureSetupTokenAndPrintIsANoOpOnAClientApp(t *testing.T) {
	remote := &pubconfig.RemoteHost{APIBaseURL: "https://host.example.com", ClientID: "app-todo"}
	for _, display := range []pubconfig.TokenDisplay{
		pubconfig.TokenDisplayBoth, pubconfig.TokenDisplayStderr, pubconfig.TokenDisplayLocalhost, pubconfig.TokenDisplayNone,
	} {
		t.Run(string(display), func(t *testing.T) {
			fq := newFakeQuerier(db.GetOIDCConfigRow{ID: 1})
			h := inner.NewOIDCConfigHandler(inner.OIDCConfigDeps{
				Queries:      fq,
				EnvRegistry:  pubconfig.ProviderRegistry{},
				TokenDisplay: display,
				Remote:       remote,
			})
			if err := handlers.EnsureSetupTokenAndPrint(context.Background(), h, display, "http://localhost:3000"); err != nil {
				t.Fatalf("EnsureSetupTokenAndPrint on a client app: %v", err)
			}
			if plain, err := h.EnsureSetupToken(context.Background()); plain != "" || err != nil {
				t.Fatalf("EnsureSetupToken on a client app = (%q, %v)", plain, err)
			}
			fq.mu.Lock()
			defer fq.mu.Unlock()
			if fq.row.SetupTokenHash.Valid {
				t.Error("a setup token hash was stored on a client app")
			}
		})
	}
}

// providerReadRefusingQuerier is a fakeQuerier whose oidc_providers read fails,
// as it does for a client app's database role, and counts the attempts.
type providerReadRefusingQuerier struct {
	*fakeQuerier
	reads int
}

func (q *providerReadRefusingQuerier) ListOIDCProviders(context.Context) ([]db.ListOIDCProvidersRow, error) {
	q.reads++
	return nil, errors.New("permission denied for table oidc_providers")
}

// A client app's boot (RefreshState, then ApplyDBOverridesToOAuth) reads no
// oidc_providers row, so it succeeds for a role that cannot read the table,
// while the same boot of an authorization host reads it.
func TestClientAppBootReadsNoOIDCProviderRow(t *testing.T) {
	t.Parallel()
	remote := &pubconfig.RemoteHost{APIBaseURL: "https://host.example.com", ClientID: "app-todo"}
	oauth, err := pubauth.NewOAuth(context.Background(), &pubconfig.Config{
		LocalAuth: pubconfig.LocalAuthConfig{JWTSecret: "test-secret-at-least-32-bytes-xx"},
	})
	if err != nil {
		t.Fatalf("NewOAuth: %v", err)
	}
	q := &providerReadRefusingQuerier{fakeQuerier: newFakeQuerier(db.GetOIDCConfigRow{ID: 1})}
	h := inner.NewOIDCConfigHandler(inner.OIDCConfigDeps{
		Queries:      q,
		OAuth:        oauth,
		EnvRegistry:  pubconfig.ProviderRegistry{},
		TokenDisplay: pubconfig.TokenDisplayStderr,
		Remote:       remote,
	})
	if err := h.RefreshState(context.Background()); err != nil {
		t.Fatalf("RefreshState on a client app: %v", err)
	}
	if err := h.ApplyDBOverridesToOAuth(context.Background()); err != nil {
		t.Fatalf("ApplyDBOverridesToOAuth on a client app: %v", err)
	}
	if q.reads != 0 {
		t.Errorf("a client app's boot read oidc_providers %d times, want 0", q.reads)
	}

	hostQ := &providerReadRefusingQuerier{fakeQuerier: newFakeQuerier(db.GetOIDCConfigRow{ID: 1})}
	host := inner.NewOIDCConfigHandler(inner.OIDCConfigDeps{
		Queries:      hostQ,
		OAuth:        oauth,
		EnvRegistry:  pubconfig.ProviderRegistry{},
		TokenDisplay: pubconfig.TokenDisplayStderr,
	})
	if err := host.RefreshState(context.Background()); err == nil || hostQ.reads != 1 {
		t.Errorf("RefreshState on a host = %v after %d oidc_providers reads, want the read's error after 1", err, hostQ.reads)
	}
}

func TestFacadeDiscoveryAnswersThroughTheRegistrar(t *testing.T) {
	t.Parallel()
	remote := &pubconfig.RemoteHost{
		APIBaseURL:   "https://host.example.com",
		AuthorizeURL: "https://host.example.com/auth/authorize",
		ClientID:     "app-todo",
	}
	r := chi.NewRouter()
	r.Route("/v1/auth", func(r chi.Router) {
		authhandlers.RegisterRoutes(r, authhandlers.New(nil, nil, nil, nil, nil, nil, nil, nil, nil, "http://gui.test", remote), nil)
	})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/auth/host", nil))
	want := `{"mode":"remote","api_base_url":"https://host.example.com","authorize_url":"https://host.example.com/auth/authorize","client_id":"app-todo"}`
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("GET /v1/auth/host = %d %s, want 200 %s", rec.Code, rec.Body, want)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
}
