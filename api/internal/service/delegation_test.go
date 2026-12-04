package service

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/moduleforge/core-api/apiresp"
	usersdb "github.com/moduleforge/mod-users/model/db"
)

// allowed reports only the limiter's decision.
func allowed(l *windowLimiter[int64], key int64) bool {
	ok, _ := l.allow(key)
	return ok
}

// authorizeAllowed reports only the service's authorize decision.
func authorizeAllowed(s *SessionService, id int64) bool {
	ok, _ := s.AllowAuthorize(id)
	return ok
}

func TestSessionLimiterRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	l := newWindowLimiter[int64](2, time.Minute, 10)
	l.now = func() time.Time { return now }
	if _, d := l.allow(1); d != time.Minute {
		t.Fatalf("fresh window delay = %v, want %v", d, time.Minute)
	}
	now = now.Add(20 * time.Second)
	if _, d := l.allow(1); d != 40*time.Second {
		t.Fatalf("mid-window delay = %v, want 40s", d)
	}
	now = now.Add(39*time.Second + 500*time.Millisecond)
	if _, d := l.allow(1); d != time.Second {
		t.Fatalf("delay near reset = %v, want it clamped to 1s", d)
	}
	now = now.Add(time.Second)
	if ok, d := l.allow(1); !ok || d != time.Minute {
		t.Fatalf("after reset = (%v, %v), want (true, %v)", ok, d, time.Minute)
	}
	var nilSvc *SessionService
	if ok, d := nilSvc.AllowAuthorize(1); ok || d != rateLimitWindow {
		t.Fatalf("nil service = (%v, %v), want (false, %v)", ok, d, rateLimitWindow)
	}
}

func TestSessionLimiter(t *testing.T) {
	t.Parallel()

	t.Run("counts every call and resets with the window", func(t *testing.T) {
		t.Parallel()
		now := time.Unix(1000, 0)
		l := newWindowLimiter[int64](2, time.Minute, 10)
		l.now = func() time.Time { return now }
		if !allowed(l, 1) || !allowed(l, 1) {
			t.Fatal("the first two calls must pass")
		}
		if allowed(l, 1) || allowed(l, 1) {
			t.Fatal("calls over the limit must be refused")
		}
		if !allowed(l, 2) {
			t.Fatal("another session has its own budget")
		}
		now = now.Add(time.Minute)
		if !allowed(l, 1) {
			t.Fatal("a new window restores the budget")
		}
	})

	t.Run("a full store of open windows still admits a new session", func(t *testing.T) {
		t.Parallel()
		now := time.Unix(1000, 0)
		l := newWindowLimiter[int64](2, time.Minute, 2)
		l.now = func() time.Time { return now }
		allowed(l, 1)
		now = now.Add(time.Second)
		allowed(l, 2)
		allowed(l, 2)
		now = now.Add(time.Second)
		if !allowed(l, 3) {
			t.Fatal("a new session must be admitted while the store is full")
		}
		if len(l.entries) != 2 || l.order.Len() != 2 {
			t.Fatalf("store holds %d entries, want 2", len(l.entries))
		}
		if _, ok := l.entries[1]; ok {
			t.Fatal("the entry with the earliest window start must be evicted")
		}
		if allowed(l, 2) {
			t.Fatal("a tracked session over the limit must still be refused")
		}
		if !allowed(l, 1) || !allowed(l, 1) || allowed(l, 1) {
			t.Fatal("an evicted session restarts with a fresh counter and is then limited")
		}
	})

	t.Run("eviction is constant work per new session", func(t *testing.T) {
		t.Parallel()
		now := time.Unix(1000, 0)
		l := newWindowLimiter[int64](5, time.Minute, 3)
		l.now = func() time.Time { return now }
		for k := int64(1); k <= 3; k++ {
			allowed(l, k)
		}
		for i := 0; i < 50; i++ {
			allowed(l, 2) // repeated calls for a tracked session never evict
		}
		if l.evicted != 0 {
			t.Fatalf("tracked-session calls evicted %d entries", l.evicted)
		}
		for k := int64(4); k < 14; k++ {
			allowed(l, k)
		}
		if l.evicted != 10 || len(l.entries) != 3 {
			t.Fatalf("evicted %d, store %d; want one eviction per new session and 3 entries", l.evicted, len(l.entries))
		}
	})

	t.Run("a nil service or limiter refuses", func(t *testing.T) {
		t.Parallel()
		var s *SessionService
		if authorizeAllowed(s, 1) {
			t.Fatal("nil service allowed a call")
		}
		if authorizeAllowed(&SessionService{}, 1) {
			t.Fatal("a service without a limiter allowed a call")
		}
		s = NewSessionService(nil, nil, nil, nil, nil, nil, nil, SessionConfig{AuthorizeRateLimit: 1})
		if !authorizeAllowed(s, 9) || authorizeAllowed(s, 9) {
			t.Fatal("the configured limit of 1 must admit one call")
		}
	})
}

func TestPickRedirectOrigin(t *testing.T) {
	t.Parallel()
	one := []usersdb.AppClientOrigin{{Origin: "https://a.example.com"}}
	two := []usersdb.AppClientOrigin{{Origin: "https://a.example.com"}, {Origin: "https://b.example.com"}}

	if got, err := pickRedirectOrigin(one, ""); err != nil || got != "https://a.example.com" {
		t.Errorf("one origin: %q, %v", got, err)
	}
	if got, err := pickRedirectOrigin(two, "https://b.example.com"); err != nil || got != "https://b.example.com" {
		t.Errorf("named registered origin: %q, %v", got, err)
	}
	for name, tc := range map[string]struct {
		rows      []usersdb.AppClientOrigin
		requested string
		want      error
	}{
		"no origin":                   {nil, "", ErrClientNotRegistered},
		"no origin with a request":    {nil, "https://a.example.com", ErrClientNotRegistered},
		"unregistered origin":         {one, "https://evil.example.com", ErrClientNotRegistered},
		"case differs from the entry": {one, "https://A.example.com", ErrClientNotRegistered},
		"prefix of a registered one":  {one, "https://a.example.co", ErrClientNotRegistered},
		"several and none named":      {two, "", apiresp.ErrInvalidInput},
	} {
		got, err := pickRedirectOrigin(tc.rows, tc.requested)
		if !errors.Is(err, tc.want) || got != "" {
			t.Errorf("%s: %q, %v; want %v", name, got, err, tc.want)
		}
	}
}

func TestDelegationErrorsTakeTheContractShape(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err    *AuthError
		detail string
	}{
		{ErrClientNotRegistered, CodeClientNotRegistered},
		{ErrDelegationNotAllowed, CodeDelegationNotAllowed},
	} {
		env := tc.err.Envelope()
		if tc.err.Status != 403 || env.Error.Code != "forbidden" || len(env.Error.Details) != 1 || env.Error.Details[0].Code != tc.detail {
			t.Errorf("%s: status %d envelope %+v", tc.detail, tc.err.Status, env)
		}
		if !errors.Is(tc.err, apiresp.ErrForbidden) {
			t.Errorf("%s does not unwrap to ErrForbidden", tc.detail)
		}
	}
}

func TestDelegationActor(t *testing.T) {
	first := ProfileView{UUID: uuid.New(), Available: false}
	second := ProfileView{UUID: uuid.New(), Available: true}
	landed := ProfileView{UUID: uuid.New(), Available: true}

	if got := delegationActor(&landed, []ProfileView{first, second}); got == nil || got.UUID != landed.UUID {
		t.Fatalf("landed profile should win, got %+v", got)
	}
	if got := delegationActor(nil, []ProfileView{first, second}); got == nil || got.UUID != second.UUID {
		t.Fatalf("fallback should be the first available view, got %+v", got)
	}
	if got := delegationActor(nil, []ProfileView{first}); got != nil {
		t.Fatalf("no available view should name no profile, got %+v", got)
	}
}
