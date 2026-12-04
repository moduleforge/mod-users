package service

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/moduleforge/core-api/apiresp"
	"github.com/moduleforge/mod-users/api/internal/config"
)

func TestWindowLimiterStringKeys(t *testing.T) {
	t.Parallel()

	t.Run("window and reset", func(t *testing.T) {
		t.Parallel()
		now := time.Unix(1000, 0)
		l := newWindowLimiter[string](2, time.Minute, 10)
		l.now = func() time.Time { return now }
		for i := 0; i < 2; i++ {
			if ok, _ := l.allow("192.0.2.1"); !ok {
				t.Fatalf("call %d within the limit refused", i+1)
			}
		}
		now = now.Add(15 * time.Second)
		ok, d := l.allow("192.0.2.1")
		if ok || d != 45*time.Second {
			t.Fatalf("over the limit = (%v, %v), want (false, 45s)", ok, d)
		}
		if ok, _ := l.allow("192.0.2.2"); !ok {
			t.Fatal("another key has its own budget")
		}
		now = now.Add(45 * time.Second)
		if ok, d := l.allow("192.0.2.1"); !ok || d != time.Minute {
			t.Fatalf("after the window = (%v, %v), want (true, 1m)", ok, d)
		}
	})

	t.Run("capacity bound", func(t *testing.T) {
		t.Parallel()
		now := time.Unix(1000, 0)
		l := newWindowLimiter[string](1, time.Minute, 4)
		l.now = func() time.Time { return now }
		for i := 0; i < 1000; i++ {
			now = now.Add(time.Millisecond)
			l.allow(fmt.Sprintf("key-%d", i))
		}
		if len(l.entries) != 4 || l.order.Len() != 4 || l.evicted != 996 {
			t.Fatalf("store = %d entries, %d ordered, %d evicted; want 4, 4, 996", len(l.entries), l.order.Len(), l.evicted)
		}
		if ok, _ := l.allow("key-999"); ok {
			t.Fatal("a tracked key over its limit must still be refused")
		}
	})

	t.Run("exhausted neither counts nor tracks", func(t *testing.T) {
		t.Parallel()
		now := time.Unix(1000, 0)
		l := newWindowLimiter[string](2, time.Minute, 10)
		l.now = func() time.Time { return now }
		if l.exhausted("k") {
			t.Fatal("an untracked key is not exhausted")
		}
		if len(l.entries) != 0 {
			t.Fatal("exhausted must not track a new key")
		}
		l.allow("k")
		for i := 0; i < 5; i++ {
			if l.exhausted("k") {
				t.Fatal("one event of two is not exhausted, and checking does not count")
			}
		}
		l.allow("k")
		if !l.exhausted("k") {
			t.Fatal("a key at its limit is exhausted")
		}
		now = now.Add(time.Minute)
		if l.exhausted("k") {
			t.Fatal("a new window restores the budget")
		}
	})
}

func TestAuthRateLimitsDefaults(t *testing.T) {
	t.Parallel()
	s := NewSessionService(nil, nil, nil, nil, nil, nil, nil, SessionConfig{})
	for name, got := range map[string][2]int{
		"handoff":          {s.limits.handoff.limit, config.DefaultHandoffRateLimit},
		"handoff code":     {s.limits.handoffCode.limit, config.DefaultHandoffCodeRateLimit},
		"token":            {s.limits.token.limit, config.DefaultTokenRateLimit},
		"refresh failures": {s.limits.refreshFailures.limit, config.DefaultRefreshFailureLimit},
	} {
		if got[0] != got[1] {
			t.Errorf("%s limit = %d, want the default %d", name, got[0], got[1])
		}
	}
	for name, l := range map[string]int{
		"handoff": s.limits.handoff.cap, "handoff code": s.limits.handoffCode.cap,
		"token": s.limits.token.cap, "refresh failures": s.limits.refreshFailures.cap,
	} {
		if l != rateLimiterCapacity {
			t.Errorf("%s capacity = %d, want %d", name, l, rateLimiterCapacity)
		}
	}
}

func TestAllowHandoffAndToken(t *testing.T) {
	t.Parallel()
	s := NewSessionService(nil, nil, nil, nil, nil, nil, nil, SessionConfig{
		HandoffRateLimit: 2, HandoffCodeRateLimit: 1, TokenRateLimit: 3,
	})

	for i := 0; i < 2; i++ {
		if ok, _ := s.AllowHandoff("192.0.2.1"); !ok {
			t.Fatalf("handoff call %d refused", i+1)
		}
	}
	if ok, d := s.AllowHandoff("192.0.2.1"); ok || d < time.Second || d > rateLimitWindow {
		t.Fatalf("handoff over the limit = (%v, %v), want a refusal with a delay in [1s, window]", ok, d)
	}
	// The token limit is separate from the handoff limit.
	for i := 0; i < 3; i++ {
		if ok, _ := s.AllowToken("192.0.2.1"); !ok {
			t.Fatalf("token call %d refused", i+1)
		}
	}
	if ok, _ := s.AllowToken("192.0.2.1"); ok {
		t.Fatal("token call over the limit allowed")
	}

	if !s.AllowHandoffCode("the-code") || s.AllowHandoffCode("the-code") {
		t.Fatal("the code limit of 1 must admit exactly one call")
	}
	if !s.AllowHandoffCode("another-code") {
		t.Fatal("another code has its own budget")
	}
	// The store holds the code's hash, never the code.
	if _, ok := s.limits.handoffCode.entries[sha256.Sum256([]byte("the-code"))]; !ok {
		t.Fatal("the code limiter must key on the code's SHA-256")
	}

	var nilSvc *SessionService
	if ok, d := nilSvc.AllowHandoff("x"); ok || d != rateLimitWindow {
		t.Fatalf("nil service handoff = (%v, %v), want a refusal", ok, d)
	}
	if ok, _ := nilSvc.AllowToken("x"); ok {
		t.Fatal("nil service token allowed")
	}
	if nilSvc.AllowHandoffCode("x") {
		t.Fatal("nil service code allowed")
	}
	bare := &SessionService{}
	if ok, _ := bare.AllowHandoff("x"); ok {
		t.Fatal("a service without limits allowed a handoff")
	}
	if ok, _ := bare.AllowToken("x"); ok {
		t.Fatal("a service without limits allowed a token call")
	}
	if bare.AllowHandoffCode("x") {
		t.Fatal("a service without limits allowed a code")
	}
	if !bare.refreshLineageExhausted(uuid.New()) {
		t.Fatal("a service without limits must refuse every lineage")
	}
}

func TestClientIPUsesTrustedProxies(t *testing.T) {
	t.Parallel()
	s := NewSessionService(nil, nil, nil, nil, nil, nil, nil, SessionConfig{
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
	})
	r := httptest.NewRequest("POST", "/v1/auth/token", nil)
	r.RemoteAddr = "10.0.0.5:443"
	r.Header.Set("X-Forwarded-For", "1.1.1.1, 198.51.100.7")
	if got := s.ClientIP(r); got != "198.51.100.7" {
		t.Fatalf("ClientIP via a trusted proxy = %q, want 198.51.100.7", got)
	}
	r.RemoteAddr = "192.0.2.1:443"
	if got := s.ClientIP(r); got != "192.0.2.1" {
		t.Fatalf("ClientIP from an untrusted peer = %q, want the peer", got)
	}
	var nilSvc *SessionService
	if got := nilSvc.ClientIP(r); got != "192.0.2.1" {
		t.Fatalf("nil service ClientIP = %q, want the peer", got)
	}
}

func TestRefreshFailureCounting(t *testing.T) {
	t.Parallel()
	s := NewSessionService(nil, nil, nil, nil, nil, nil, nil, SessionConfig{RefreshFailureLimit: 2})
	now := time.Unix(1000, 0)
	s.limits.refreshFailures.now = func() time.Time { return now }
	lineage, other := uuid.New(), uuid.New()
	if s.refreshLineageExhausted(lineage) {
		t.Fatal("a lineage with no failures is not exhausted")
	}
	s.recordRefreshFailure(lineage)
	if s.refreshLineageExhausted(lineage) {
		t.Fatal("one failure of two is within the limit")
	}
	s.recordRefreshFailure(lineage)
	if !s.refreshLineageExhausted(lineage) {
		t.Fatal("a lineage at its failure limit is exhausted")
	}
	if s.refreshLineageExhausted(other) {
		t.Fatal("another lineage has its own budget")
	}
	now = now.Add(rateLimitWindow)
	if s.refreshLineageExhausted(lineage) {
		t.Fatal("the failure count resets with the window")
	}
}

func TestRefreshFailureClassification(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"session revoked":     {ErrSessionRevoked, true},
		"reuse":               {ErrRefreshReuse, true},
		"profile unavailable": {ProfileUnavailable("not_held"), true},
		"app login":           {ErrAppLoginNotGranted, true},
		"step-up":             {ErrStepUpRequired, true},
		"wrapped refusal":     {fmt.Errorf("x: %w", ErrSessionRevoked), true},
		"internal error":      {errors.New("sessions: load session: boom"), false},
		"lineage limited":     {ErrRefreshLineageLimited, false},
	} {
		if got := refreshFailure(tc.err); got != tc.want {
			t.Errorf("%s: refreshFailure = %v, want %v", name, got, tc.want)
		}
	}
	if !errors.Is(ErrRefreshLineageLimited, apiresp.ErrRateLimited) {
		t.Fatal("ErrRefreshLineageLimited must wrap apiresp.ErrRateLimited")
	}
}

func TestPerClientIPLimitsKeyIPv6ByPrefix(t *testing.T) {
	t.Parallel()
	s := NewSessionService(nil, nil, nil, nil, nil, nil, nil, SessionConfig{
		HandoffRateLimit: 1, TokenRateLimit: 1,
	})
	for name, allow := range map[string]func(string) (bool, time.Duration){
		"handoff": s.AllowHandoff, "token": s.AllowToken,
	} {
		if ok, _ := allow("2001:db8:1:2::1"); !ok {
			t.Fatalf("%s: first call refused", name)
		}
		if ok, _ := allow("2001:db8:1:2:ffff::9"); ok {
			t.Errorf("%s: a second address in the same /64 got a fresh budget", name)
		}
		if ok, _ := allow("2001:db8:1:3::1"); !ok {
			t.Errorf("%s: an address in another /64 shares the budget", name)
		}
	}
}
