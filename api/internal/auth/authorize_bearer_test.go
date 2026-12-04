package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/moduleforge/mod-users/api/internal/config"
)

func TestIsVerificationFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"no header":           {ErrNoAuthHeader, true},
		"invalid token":       {ErrInvalidToken, true},
		"wrapped invalid":     {fmt.Errorf("verify: %w", ErrInvalidToken), true},
		"session revoked":     {&NotLiveError{Status: "session_revoked"}, true},
		"profile unavailable": {&NotLiveError{Status: "inactive"}, true},
		"internal error":      {errors.New("db down"), false},
		"nil":                 {nil, false},
	} {
		if got := IsVerificationFailure(tc.err); got != tc.want {
			t.Errorf("%s: IsVerificationFailure = %v, want %v", name, got, tc.want)
		}
	}
}

func TestRequireAuthorizeBearerAuth_Refusals(t *testing.T) {
	s, v, _ := newTestKeys(t)
	_, otherV, _ := newTestKeys(t)
	tok, _ := issueSession(t, s, nil)

	for name, tc := range map[string]struct {
		a    *Authenticator
		req  func() *http.Request
		want int
		code string
	}{
		"no header": {
			newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: liveSession()}),
			func() *http.Request { return bearerRequest("") }, http.StatusUnauthorized, "unauthenticated",
		},
		"malformed header": {
			newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: liveSession()}),
			func() *http.Request {
				r := bearerRequest("")
				r.Header.Set("Authorization", "Basic eDp5")
				return r
			}, http.StatusUnauthorized, "unauthenticated",
		},
		"garbage token": {
			newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: liveSession()}),
			func() *http.Request { return bearerRequest("not-a-token") }, http.StatusUnauthorized, "unauthenticated",
		},
		"token signed by another key": {
			newTestAuthenticator(otherV, config.AuthConfig{}, &stubLiveness{res: liveSession()}),
			func() *http.Request { return bearerRequest(tok) }, http.StatusUnauthorized, "unauthenticated",
		},
		"revoked session": {
			newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: livenessResult{Status: "session_revoked"}}),
			func() *http.Request { return bearerRequest(tok) }, http.StatusUnauthorized, "unauthenticated",
		},
		"profile unavailable": {
			newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: livenessResult{Status: "inactive"}}),
			func() *http.Request { return bearerRequest(tok) }, http.StatusUnauthorized, "unauthenticated",
		},
		"internal error": {
			newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{err: errors.New("db down")}),
			func() *http.Request { return bearerRequest(tok) }, http.StatusInternalServerError, "internal_error",
		},
	} {
		t.Run(name, func(t *testing.T) {
			next := &recorder{}
			rec := httptest.NewRecorder()
			NewRequireAuthorizeBearerAuth(tc.a)(next).ServeHTTP(rec, tc.req())
			if next.called {
				t.Fatal("next must not be called")
			}
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
			var b errorBody
			if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if b.Error.Code != tc.code {
				t.Errorf("code = %q, want %q", b.Error.Code, tc.code)
			}
			if tc.want == http.StatusUnauthorized && len(b.Error.Details) != 0 {
				t.Errorf("details = %+v, want none", b.Error.Details)
			}
		})
	}
}

func TestRequireAuthorizeBearerAuth_LiveSessionPasses(t *testing.T) {
	s, v, _ := newTestKeys(t)
	tok, _ := issueSession(t, s, nil)
	next := &recorder{}
	rec := httptest.NewRecorder()
	a := newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: liveSession()})
	NewRequireAuthorizeBearerAuth(a)(next).ServeHTTP(rec, bearerRequest(tok))
	if !next.called {
		t.Fatalf("a live session was refused: %d %s", rec.Code, rec.Body)
	}
}
