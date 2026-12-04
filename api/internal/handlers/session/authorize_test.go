package session

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	localauth "github.com/moduleforge/mod-users/api/internal/auth"
	svc "github.com/moduleforge/mod-users/api/internal/service"
)

// validChallenge is the S256 challenge of the RFC 7636 example verifier.
var validChallenge = localauth.HandoffChallenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk")

func authorizeBody(over map[string]any) string {
	b := map[string]any{
		"client_id": "app-todo", "code_challenge": validChallenge,
		"code_challenge_method": "S256", "state": "opaque-state",
	}
	for k, v := range over {
		if v == nil {
			delete(b, k)
		} else {
			b[k] = v
		}
	}
	raw, _ := json.Marshal(b)
	return string(raw)
}

func postAuthorize(r http.Handler, id *localauth.Identity, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/authorize", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if id != nil {
		req = req.WithContext(localauth.WithIdentity(req.Context(), id))
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func hostIdentity() *localauth.Identity {
	return &localauth.Identity{
		PrincipalKind: localauth.PrincipalKindUser, SessionID: 9, SessionUUID: uuid.New(), ProfileUUID: uuid.New(),
	}
}

// Stateless request faults are 400 with a per-field code before the service
// is reached (a service without a pool would answer 500).
func TestAuthorizeRequestShape(t *testing.T) {
	t.Parallel()
	r := chi.NewRouter()
	RegisterSessionRoutes(r, NewSessionHandler(nil, nil, nil), nil)
	for name, tc := range map[string]struct {
		body, detail string
	}{
		"missing client_id":        {authorizeBody(map[string]any{"client_id": nil}), "users.client_id_required"},
		"long client_id":           {authorizeBody(map[string]any{"client_id": strings.Repeat("a", 129)}), "users.client_id_invalid"},
		"missing code_challenge":   {authorizeBody(map[string]any{"code_challenge": nil}), "users.code_challenge_required"},
		"short code_challenge":     {authorizeBody(map[string]any{"code_challenge": validChallenge[:42]}), "users.code_challenge_invalid"},
		"non-base64url challenge":  {authorizeBody(map[string]any{"code_challenge": strings.Repeat("+", 43)}), "users.code_challenge_invalid"},
		"plain method":             {authorizeBody(map[string]any{"code_challenge_method": "plain"}), "users.code_challenge_method_invalid"},
		"missing method":           {authorizeBody(map[string]any{"code_challenge_method": nil}), "users.code_challenge_method_invalid"},
		"lowercase method":         {authorizeBody(map[string]any{"code_challenge_method": "s256"}), "users.code_challenge_method_invalid"},
		"missing state":            {authorizeBody(map[string]any{"state": nil}), "users.state_required"},
		"long state":               {authorizeBody(map[string]any{"state": strings.Repeat("s", 513)}), "users.state_invalid"},
		"caller-supplied redirect": {authorizeBody(map[string]any{"redirect_uri": "https://evil.example.com"}), "invalid_json_body"},
		"malformed body":           {`{"client_id":`, "invalid_json_body"},
		"long redirect_origin":     {authorizeBody(map[string]any{"redirect_origin": "https://" + strings.Repeat("a", 2048)}), "users.redirect_origin_invalid"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := postAuthorize(r, hostIdentity(), tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body)
			}
			if body := rec.Body.String(); !strings.Contains(body, `"invalid_input"`) || !strings.Contains(body, `"`+tc.detail+`"`) {
				t.Errorf("body = %s, want invalid_input with %q", body, tc.detail)
			}
			if strings.Contains(rec.Body.String(), "redirect_url") {
				t.Errorf("an error carried a redirect_url: %s", rec.Body)
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
			}
		})
	}
}

// The per-session limit counts every call, answers 429 rate_limited once it
// is exceeded, and never outranks a 400.
func TestAuthorizeRateLimit(t *testing.T) {
	t.Parallel()
	sessions := svc.NewSessionService(nil, nil, nil, nil, nil, nil, nil, svc.SessionConfig{AuthorizeRateLimit: 2})
	r := chi.NewRouter()
	RegisterSessionRoutes(r, NewSessionHandler(sessions, nil, nil), nil)
	id := hostIdentity()

	// Two calls are within the limit; the first is a 400 and still counts.
	if rec := postAuthorize(r, id, `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("first call = %d, want 400", rec.Code)
	}
	// The service has no database: a call within the limit reaches it (500).
	if rec := postAuthorize(r, id, authorizeBody(nil)); rec.Code != http.StatusInternalServerError {
		t.Fatalf("second call = %d, want the service's 500: %s", rec.Code, rec.Body)
	}
	rec := postAuthorize(r, id, authorizeBody(nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third call = %d, want 429: %s", rec.Code, rec.Body)
	}
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Error.Code != "rate_limited" {
		t.Fatalf("429 body = %s, want error.code rate_limited", rec.Body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if secs, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || secs < 1 || secs > 60 {
		t.Errorf("Retry-After = %q, want integer seconds in [1, 60]", rec.Header().Get("Retry-After"))
	}
	// A malformed request over the limit is still a 400.
	if rec := postAuthorize(r, id, `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed call over the limit = %d, want 400", rec.Code)
	}
	// Another session keeps its own budget.
	other := hostIdentity()
	other.SessionID = 10
	if rec := postAuthorize(r, other, authorizeBody(nil)); rec.Code != http.StatusInternalServerError {
		t.Fatalf("another session = %d, want to reach the service", rec.Code)
	}
}

// A client-credentials caller holds no session and cannot authorize.
func TestAuthorizeRefusesANonInteractiveCaller(t *testing.T) {
	t.Parallel()
	r := chi.NewRouter()
	RegisterSessionRoutes(r, NewSessionHandler(nil, nil, nil), nil)
	rec := postAuthorize(r, &localauth.Identity{PrincipalKind: localauth.PrincipalKindServiceAccount, CredentialID: 4}, authorizeBody(nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

// A token carrying a registered client app's audience authenticates on the
// session routes but cannot authorize: 403 users.delegation_not_allowed
// before the service is reached (the service here has no database).
func TestAuthorizeRefusesAClientAudience(t *testing.T) {
	t.Parallel()
	sessions := svc.NewSessionService(nil, nil, nil, nil, nil, nil, nil, svc.SessionConfig{AuthorizeRateLimit: 10})
	r := chi.NewRouter()
	RegisterSessionRoutes(r, NewSessionHandler(sessions, nil, nil), nil)
	id := hostIdentity()
	id.ClientAudience = true
	rec := postAuthorize(r, id, authorizeBody(nil))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), svc.CodeDelegationNotAllowed) {
		t.Fatalf("status = %d body = %s, want 403 %s", rec.Code, rec.Body, svc.CodeDelegationNotAllowed)
	}
	if strings.Contains(rec.Body.String(), "redirect_url") {
		t.Errorf("the refusal carried a redirect_url: %s", rec.Body)
	}
}

func TestWriteAuthorizeErrorGivesTheGateRefusalTheContractShape(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	writeAuthorizeError(rec, httptest.NewRequest(http.MethodPost, "/authorize", nil), svc.ErrAppLoginNotGranted)
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Details []struct {
				Code string `json:"code"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusForbidden || env.Error.Code != "forbidden" || len(env.Error.Details) != 1 ||
		env.Error.Details[0].Code != "users.app_login_not_granted" {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
}
