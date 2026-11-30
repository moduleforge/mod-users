package me

import (
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/moduleforge/mod-users/api/internal/config"
)

type linkStub struct{}

func (linkStub) LinkStart(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

var localMeRoutes = []string{
	"GET /", "PUT /", "GET /profiles",
	"POST /profiles/{uuid}/accept", "POST /profiles/{uuid}/decline", "POST /profiles/{uuid}/leave",
	"GET /identifiers", "POST /identifiers", "POST /identifiers/{uuid}/verify",
	"POST /identifiers/{uuid}/verification", "PUT /identifiers/{uuid}/primary", "DELETE /identifiers/{uuid}",
	"GET /credentials", "POST /credentials/password", "POST /credentials/ssh-keys",
	"PATCH /credentials/{uuid}", "DELETE /credentials/{uuid}",
	"GET /sessions", "DELETE /sessions/{uuid}", "POST /upgrade",
	"POST /credentials/oidc/{provider}/start",
}

// The reads a client app keeps touch neither a session table nor a write.
var remoteMeRoutes = []string{"GET /", "GET /identifiers", "GET /credentials"}

func mounted(t *testing.T, r chi.Routes) []string {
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

func TestRegisterMeRoutesByHostMode(t *testing.T) {
	t.Parallel()
	remote := &config.RemoteHost{APIBaseURL: "https://host.example.com", ClientID: "app-todo"}
	cases := []struct {
		name   string
		remote *config.RemoteHost
		want   []string
	}{
		{"local host mode", nil, localMeRoutes},
		{"remote host mode", remote, remoteMeRoutes},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := chi.NewRouter()
			RegisterMeRoutes(r, NewMeHandler(nil, nil, tc.remote), linkStub{})
			got := mounted(t, r)
			want := append([]string(nil), tc.want...)
			sort.Strings(want)
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("routes:\n got %v\nwant %v", got, want)
			}

			// Every local route outside the mounted set is refused: 404, or 405
			// for a method on a path whose read stays mounted. The mounted
			// ones are reached (500 here: no identity, mounted outside
			// RequireAuth).
			mountedSet := map[string]bool{}
			mountedPaths := map[string]bool{}
			for _, m := range want {
				mountedSet[m] = true
				_, p, _ := strings.Cut(m, " ")
				mountedPaths[p] = true
			}
			for _, route := range localMeRoutes {
				method, path, _ := strings.Cut(route, " ")
				path = strings.NewReplacer("{uuid}", "11111111-1111-1111-1111-111111111111", "{provider}", "google").Replace(path)
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(`{}`)))
				if mountedSet[route] && rec.Code == http.StatusNotFound {
					t.Errorf("%s answers 404, want it mounted", route)
				}
				if mountedSet[route] {
					continue
				}
				wantCode := http.StatusNotFound
				if _, p, _ := strings.Cut(route, " "); mountedPaths[p] {
					wantCode = http.StatusMethodNotAllowed
				}
				if rec.Code != wantCode {
					t.Errorf("%s = %d, want %d (not mounted)", route, rec.Code, wantCode)
				}
			}
		})
	}
}
