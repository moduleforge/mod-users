package session

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/moduleforge/mod-users/api/internal/config"
)

type stepUpStub struct{}

func (stepUpStub) StepUpStart(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

var sessionRoutes = []struct{ method, path string }{
	{http.MethodGet, "/"}, {http.MethodPost, "/switch"}, {http.MethodPost, "/fork"},
	{http.MethodPost, "/step-up/password"}, {http.MethodPost, "/step-up/email-code/request"},
	{http.MethodPost, "/step-up/email-code/verify"}, {http.MethodPost, "/logout"},
	{http.MethodPost, "/step-up/oidc/google/start"}, {http.MethodPost, "/authorize"},
}

// A client app mounts no /v1/session route: every session operation is
// performed against the authorization host.
func TestRegisterSessionRoutesRemoteHostMountsNothing(t *testing.T) {
	t.Parallel()
	remote := &config.RemoteHost{APIBaseURL: "https://host.example.com", ClientID: "app-todo"}
	r := chi.NewRouter()
	RegisterSessionRoutes(r, NewSessionHandler(nil, remote, nil), stepUpStub{})

	var mounted int
	_ = chi.Walk(r, func(string, string, http.Handler, ...func(http.Handler) http.Handler) error {
		mounted++
		return nil
	})
	if mounted != 0 {
		t.Fatalf("%d routes mounted on a client app, want none", mounted)
	}
	for _, rt := range sessionRoutes {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(rt.method, rt.path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s: status = %d, want 404", rt.method, rt.path, rec.Code)
		}
	}
}

// A local host mounts every route, including the OIDC step-up start when the
// OIDC handler is wired.
func TestRegisterSessionRoutesLocalHostMountsTheOIDCStepUpStart(t *testing.T) {
	t.Parallel()
	r := chi.NewRouter()
	RegisterSessionRoutes(r, NewSessionHandler(nil, nil, nil), stepUpStub{})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/step-up/oidc/google/start", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("step-up start: status = %d, want 204 from the stub", rec.Code)
	}

	r = chi.NewRouter()
	RegisterSessionRoutes(r, NewSessionHandler(nil, nil, nil), nil)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/step-up/oidc/google/start", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("step-up start without an OIDC handler: status = %d, want 404", rec.Code)
	}
}
