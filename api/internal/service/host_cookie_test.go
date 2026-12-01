package service

import (
	"context"
	"testing"

	usersdb "github.com/moduleforge/mod-users/model/db"
)

// A client app (AUTH_HOST_URL set) never issues a host cookie: the issuer
// returns before touching the database (the querier here is nil).
func TestIssueHostCookieIsOffOnAClientApp(t *testing.T) {
	t.Parallel()
	s := &SessionService{cfg: SessionConfig{IssueHostCookies: false}}
	sc := sessionContext{sess: usersdb.Session{ID: 7}}
	for name, issue := range map[string]func() (*HostCookie, error){
		"sign-in": func() (*HostCookie, error) { return s.issueHostCookieInTx(context.Background(), nil, sc) },
		"handoff": func() (*HostCookie, error) { return s.issueHostCookieOnceInTx(context.Background(), nil, sc) },
	} {
		if hc, err := issue(); hc != nil || err != nil {
			t.Errorf("%s: issued %+v (err %v), want nothing", name, hc, err)
		}
	}
}

func TestWellFormedHostCookie(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]bool{
		"":      false,
		"short": false,
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA":  true,
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA+":  false,
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA": false,
	} {
		if got := wellFormedHostCookie(v); got != want {
			t.Errorf("wellFormedHostCookie(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestOriginOf(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"http://localhost:3000":        "http://localhost:3000",
		"HTTPS://Host.Example/manage/": "https://host.example",
		"https://mfmanager.localhost":  "https://mfmanager.localhost",
		"":                             "",
		"not a url":                    "",
	} {
		if got := originOf(in); got != want {
			t.Errorf("originOf(%q) = %q, want %q", in, got, want)
		}
	}
}
