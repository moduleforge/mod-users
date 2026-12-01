package service

import (
	"errors"
	"testing"
	"time"

	"github.com/moduleforge/core-api/apiresp"
	usersdb "github.com/moduleforge/mod-users/model/db"
)

func TestSessionLimiter(t *testing.T) {
	t.Parallel()

	t.Run("counts every call and resets with the window", func(t *testing.T) {
		t.Parallel()
		now := time.Unix(1000, 0)
		l := newSessionLimiter(2, time.Minute, 10)
		l.now = func() time.Time { return now }
		if !l.allow(1) || !l.allow(1) {
			t.Fatal("the first two calls must pass")
		}
		if l.allow(1) || l.allow(1) {
			t.Fatal("calls over the limit must be refused")
		}
		if !l.allow(2) {
			t.Fatal("another session has its own budget")
		}
		now = now.Add(time.Minute)
		if !l.allow(1) {
			t.Fatal("a new window restores the budget")
		}
	})

	t.Run("the store is bounded and fails closed while every window is open", func(t *testing.T) {
		t.Parallel()
		now := time.Unix(1000, 0)
		l := newSessionLimiter(5, time.Minute, 2)
		l.now = func() time.Time { return now }
		l.allow(1)
		l.allow(2)
		if l.allow(3) {
			t.Fatal("a third session must be refused while the store is full")
		}
		if len(l.entries) != 2 {
			t.Fatalf("store grew to %d entries, want 2", len(l.entries))
		}
		now = now.Add(time.Minute)
		if !l.allow(3) {
			t.Fatal("expired windows must be swept to admit a new session")
		}
		if len(l.entries) != 1 {
			t.Fatalf("store holds %d entries after the sweep, want 1", len(l.entries))
		}
	})

	t.Run("a nil service or limiter refuses", func(t *testing.T) {
		t.Parallel()
		var s *SessionService
		if s.AllowAuthorize(1) {
			t.Fatal("nil service allowed a call")
		}
		if (&SessionService{}).AllowAuthorize(1) {
			t.Fatal("a service without a limiter allowed a call")
		}
		s = NewSessionService(nil, nil, nil, nil, nil, nil, nil, SessionConfig{AuthorizeRateLimit: 1})
		if !s.AllowAuthorize(9) || s.AllowAuthorize(9) {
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
