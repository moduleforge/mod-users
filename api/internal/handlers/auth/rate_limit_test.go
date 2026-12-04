package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	svc "github.com/moduleforge/mod-users/api/internal/service"
)

// rateLimitHandler is a Handler whose session service carries only the rate
// limits: every call below is decided before a service flow runs, and a
// call that reached one would fail for want of a database.
func rateLimitHandler(cfg svc.SessionConfig) *Handler {
	sessions := svc.NewSessionService(nil, nil, nil, nil, nil, nil, nil, cfg)
	return New(nil, nil, nil, nil, nil, nil, sessions, nil, nil, "http://gui.test", nil)
}

func rateLimitPost(h http.HandlerFunc, remote, xff, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = remote
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

// wantRateLimited fails unless rec is 429 rate_limited, with a Retry-After in
// whole seconds within [1, 60] when withDelay and none otherwise.
func wantRateLimited(t *testing.T, rec *httptest.ResponseRecorder, withDelay bool) {
	t.Helper()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429; body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code != "rate_limited" {
		t.Fatalf("body = %s, want error.code rate_limited", rec.Body.String())
	}
	ra := rec.Header().Get("Retry-After")
	if !withDelay {
		if ra != "" {
			t.Fatalf("Retry-After = %q, want none", ra)
		}
		return
	}
	if secs, err := strconv.Atoi(ra); err != nil || secs < 1 || secs > 60 {
		t.Fatalf("Retry-After = %q, want integer seconds in [1, 60]", ra)
	}
}

func TestTokenRateLimitPerClientIP(t *testing.T) {
	t.Parallel()
	h := rateLimitHandler(svc.SessionConfig{TokenRateLimit: 2})
	// Calls refused for their shape still count.
	for i := 0; i < 2; i++ {
		if rec := rateLimitPost(h.Token, "192.0.2.1:1000", "", `{}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("call %d = %d, want 400", i+1, rec.Code)
		}
	}
	wantRateLimited(t, rateLimitPost(h.Token, "192.0.2.1:1000", "", `{"grant_type":"refresh_token"}`), true)
	wantRateLimited(t, rateLimitPost(h.Token, "192.0.2.1:2000", "", `{"grant_type":"client_credentials"}`), true)
	// A malformed body over the limit is still a 400.
	if rec := rateLimitPost(h.Token, "192.0.2.1:1000", "", `{"grant_type":`); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed call over the limit = %d, want 400", rec.Code)
	}
	// Another address keeps its own budget; an untrusted peer's
	// X-Forwarded-For does not move it to another key.
	if rec := rateLimitPost(h.Token, "192.0.2.2:1000", "", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("another client = %d, want 400", rec.Code)
	}
	wantRateLimited(t, rateLimitPost(h.Token, "192.0.2.1:1000", "198.51.100.9", `{}`), true)
}

func TestTokenRateLimitBehindTrustedProxy(t *testing.T) {
	t.Parallel()
	h := rateLimitHandler(svc.SessionConfig{
		TokenRateLimit: 1, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
	})
	if rec := rateLimitPost(h.Token, "10.0.0.1:1", "198.51.100.1", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("first client = %d, want 400", rec.Code)
	}
	// Each forwarded client has its own budget behind the same proxy.
	if rec := rateLimitPost(h.Token, "10.0.0.1:1", "198.51.100.2", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("second client = %d, want 400", rec.Code)
	}
	// A spoofed leftmost entry does not escape the client's own key.
	wantRateLimited(t, rateLimitPost(h.Token, "10.0.0.1:1", "203.0.113.50, 198.51.100.1", `{}`), true)
}

func TestHandoffRateLimitPerClientIP(t *testing.T) {
	t.Parallel()
	h := rateLimitHandler(svc.SessionConfig{HandoffRateLimit: 2})
	for i := 0; i < 2; i++ {
		if rec := rateLimitPost(h.Handoff, "192.0.2.1:1000", "", `{}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("call %d = %d, want 400", i+1, rec.Code)
		}
	}
	wantRateLimited(t, rateLimitPost(h.Handoff, "192.0.2.1:1000", "", `{"code":"c","verifier":"v"}`), true)
	if rec := rateLimitPost(h.Handoff, "192.0.2.1:1000", "", `{"code":`); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed call over the limit = %d, want 400", rec.Code)
	}
	if rec := rateLimitPost(h.Handoff, "2001:db8::1", "", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("another client = %d, want 400", rec.Code)
	}
}

func TestHandoffRateLimitPerCode(t *testing.T) {
	t.Parallel()
	h := rateLimitHandler(svc.SessionConfig{HandoffCodeRateLimit: 2})
	// Calls naming the code count, from any address, even when refused for a
	// missing verifier.
	for i, remote := range []string{"192.0.2.1:1", "192.0.2.2:1"} {
		if rec := rateLimitPost(h.Handoff, remote, "", `{"code":"the-code"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("call %d = %d, want 400", i+1, rec.Code)
		}
	}
	// Over the code's limit a well-formed redemption is refused before the
	// code is read, with no Retry-After: the delay reports only the caller's
	// own client-IP limit.
	wantRateLimited(t, rateLimitPost(h.Handoff, "192.0.2.3:1", "", `{"code":"the-code","verifier":"v"}`), false)
	// A missing verifier is still a 400 over the code's limit.
	if rec := rateLimitPost(h.Handoff, "192.0.2.3:1", "", `{"code":"the-code"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing verifier over the code limit = %d, want 400", rec.Code)
	}
	// A body without a code counts toward no code.
	if rec := rateLimitPost(h.Handoff, "192.0.2.3:1", "", `{"verifier":"v"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing code = %d, want 400", rec.Code)
	}
}

func TestHandoffClientIPRefusalWinsWithItsDelay(t *testing.T) {
	t.Parallel()
	h := rateLimitHandler(svc.SessionConfig{HandoffRateLimit: 1, HandoffCodeRateLimit: 1})
	if rec := rateLimitPost(h.Handoff, "192.0.2.1:1", "", `{"code":"c"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("first call = %d, want 400", rec.Code)
	}
	// Both limits are now spent for this address and code: the client-IP
	// refusal answers, with its delay.
	wantRateLimited(t, rateLimitPost(h.Handoff, "192.0.2.1:1", "", `{"code":"c","verifier":"v"}`), true)
}
