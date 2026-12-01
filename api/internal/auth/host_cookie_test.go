package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// setCookieHeaders returns the Set-Cookie headers of rec.
func setCookieHeaders(rec *httptest.ResponseRecorder) []string {
	return rec.Result().Header.Values("Set-Cookie")
}

// attrs splits a Set-Cookie header into its name=value pair and its
// attributes, keyed by lowercase attribute name.
func attrs(t *testing.T, header string) (nameValue string, out map[string]string) {
	t.Helper()
	parts := strings.Split(header, ";")
	out = map[string]string{}
	for _, p := range parts[1:] {
		p = strings.TrimSpace(p)
		k, v, _ := strings.Cut(p, "=")
		out[strings.ToLower(k)] = v
	}
	return strings.TrimSpace(parts[0]), out
}

func TestSetHostCookieAttributes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	expires := now.Add(30 * 24 * time.Hour)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil)
	SetHostCookie(rec, r, "", "opaque-value", expires, now)

	got := setCookieHeaders(rec)
	if len(got) != 2 {
		t.Fatalf("Set-Cookie headers = %d (%v), want 2 (one per path)", len(got), got)
	}
	wantPaths := []string{"/v1/session/authorize", "/v1/session/logout"}
	for i, h := range got {
		nv, a := attrs(t, h)
		if nv != "mf_host_session=opaque-value" {
			t.Errorf("cookie %d name=value = %q", i, nv)
		}
		if a["path"] != wantPaths[i] {
			t.Errorf("cookie %d Path = %q, want %q", i, a["path"], wantPaths[i])
		}
		if _, ok := a["httponly"]; !ok {
			t.Errorf("cookie %d is not HttpOnly: %s", i, h)
		}
		if _, ok := a["secure"]; !ok {
			t.Errorf("cookie %d is not Secure: %s", i, h)
		}
		if a["samesite"] != "Strict" {
			t.Errorf("cookie %d SameSite = %q, want Strict", i, a["samesite"])
		}
		if _, ok := a["domain"]; ok {
			t.Errorf("cookie %d carries a Domain attribute (must be host-only): %s", i, h)
		}
		if a["max-age"] != "2592000" {
			t.Errorf("cookie %d Max-Age = %q, want the session's remaining life 2592000", i, a["max-age"])
		}
		if a["expires"] != expires.Format(http.TimeFormat) {
			t.Errorf("cookie %d Expires = %q, want %q", i, a["expires"], expires.Format(http.TimeFormat))
		}
	}
}

func TestClearHostCookieAttributes(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	ClearHostCookie(rec, httptest.NewRequest(http.MethodPost, "/v1/session/logout", nil), "")
	got := setCookieHeaders(rec)
	if len(got) != 2 {
		t.Fatalf("Set-Cookie headers = %d (%v), want 2 (one per path)", len(got), got)
	}
	wantPaths := []string{"/v1/session/authorize", "/v1/session/logout"}
	for i, h := range got {
		nv, a := attrs(t, h)
		if nv != "mf_host_session=" {
			t.Errorf("cleared cookie %d name=value = %q, want an empty value", i, nv)
		}
		if a["max-age"] != "0" {
			t.Errorf("cleared cookie %d Max-Age = %q, want 0", i, a["max-age"])
		}
		if a["path"] != wantPaths[i] || a["samesite"] != "Strict" {
			t.Errorf("cleared cookie %d Path %q SameSite %q", i, a["path"], a["samesite"])
		}
		for _, flag := range []string{"httponly", "secure"} {
			if _, ok := a[flag]; !ok {
				t.Errorf("cleared cookie %d lacks %s: %s", i, flag, h)
			}
		}
		if _, ok := a["domain"]; ok {
			t.Errorf("cleared cookie %d carries a Domain attribute: %s", i, h)
		}
	}
}

func TestSetHostCookieSkipsAnExpiredOrEmptyValue(t *testing.T) {
	t.Parallel()
	now := time.Now()
	for name, tc := range map[string]struct {
		value   string
		expires time.Time
	}{
		"expired": {"v", now.Add(-time.Second)},
		"empty":   {"", now.Add(time.Hour)},
	} {
		rec := httptest.NewRecorder()
		SetHostCookie(rec, httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil), "", tc.value, tc.expires, now)
		if got := setCookieHeaders(rec); len(got) != 0 {
			t.Errorf("%s: Set-Cookie = %v, want none", name, got)
		}
	}
	rec := httptest.NewRecorder()
	SetIssuedHostCookie(rec, httptest.NewRequest(http.MethodPost, "/v1/auth/login", nil), nil)
	if got := setCookieHeaders(rec); len(got) != 0 {
		t.Errorf("nil issued cookie: Set-Cookie = %v, want none", got)
	}
}

// SetIssuedHostCookie sets the cookie only on a request that passes the host
// cookie's request checks against the issued host origin.
func TestSetIssuedHostCookieAppliesTheRequestChecks(t *testing.T) {
	t.Parallel()
	const hostOrigin = "https://host.example.test"
	issued := &IssuedHostCookie{Value: "opaque-value", ExpiresAt: time.Now().Add(time.Hour), HostOrigin: hostOrigin}
	for name, tc := range map[string]struct {
		headers map[string]string
		want    int
	}{
		"same-origin json":                 {map[string]string{"Sec-Fetch-Site": "same-origin", "Content-Type": "application/json"}, 2},
		"host Origin without fetch data":   {map[string]string{"Origin": hostOrigin, "Content-Type": "application/json"}, 2},
		"cross-site text/plain":            {map[string]string{"Sec-Fetch-Site": "cross-site", "Content-Type": "text/plain"}, 0},
		"cross-site json":                  {map[string]string{"Sec-Fetch-Site": "cross-site", "Content-Type": "application/json"}, 0},
		"same-site":                        {map[string]string{"Sec-Fetch-Site": "same-site", "Content-Type": "application/json"}, 0},
		"foreign Origin":                   {map[string]string{"Origin": "https://evil.example.test", "Content-Type": "application/json"}, 0},
		"null Origin":                      {map[string]string{"Origin": "null", "Content-Type": "application/json"}, 0},
		"no Origin and no fetch data":      {map[string]string{"Content-Type": "application/json"}, 0},
		"same-origin form":                 {map[string]string{"Sec-Fetch-Site": "same-origin", "Content-Type": "application/x-www-form-urlencoded"}, 0},
		"same-origin without content type": {map[string]string{"Sec-Fetch-Site": "same-origin"}, 0},
	} {
		r := httptest.NewRequest(http.MethodPost, "/v1/auth/login", strings.NewReader(`{}`))
		for k, v := range tc.headers {
			r.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		SetIssuedHostCookie(rec, r, issued)
		if got := setCookieHeaders(rec); len(got) != tc.want {
			t.Errorf("%s: Set-Cookie = %v, want %d headers", name, got, tc.want)
		}
	}
	// Without a known host origin the Origin fallback sets nothing.
	r := httptest.NewRequest(http.MethodPost, "/v1/auth/login", strings.NewReader(`{}`))
	r.Header.Set("Origin", hostOrigin)
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	SetIssuedHostCookie(rec, r, &IssuedHostCookie{Value: "v", ExpiresAt: time.Now().Add(time.Hour)})
	if got := setCookieHeaders(rec); len(got) != 0 {
		t.Errorf("unknown host origin: Set-Cookie = %v, want none", got)
	}
}

func TestHostCookiePaths(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		path, base string
		want       [2]string
	}{
		"root mount":                {"/v1/auth/login", "", [2]string{"/v1/session/authorize", "/v1/session/logout"}},
		"mount prefix from request": {"/manage/v1/auth/login", "", [2]string{"/manage/v1/session/authorize", "/manage/v1/session/logout"}},
		"same prefix at logout":     {"/manage/v1/session/logout", "", [2]string{"/manage/v1/session/authorize", "/manage/v1/session/logout"}},
		"USERS_COOKIE_PATH wins":    {"/v1/auth/login", "/manage", [2]string{"/manage/v1/session/authorize", "/manage/v1/session/logout"}},
		"invalid configured base":   {"/v1/auth/login", "/bad;path", [2]string{"/v1/session/authorize", "/v1/session/logout"}},
		"invalid request prefix":    {"/a;b/v1/auth/login", "", [2]string{"/v1/session/authorize", "/v1/session/logout"}},
		"no api marker":             {"/healthz", "", [2]string{"/v1/session/authorize", "/v1/session/logout"}},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://host.test"+tc.path, nil)
		if got := HostCookiePaths(r, tc.base); got != tc.want {
			t.Errorf("%s: paths = %v, want %v", name, got, tc.want)
		}
	}
}

func TestHostCookieValues(t *testing.T) {
	t.Parallel()
	r := httptest.NewRequest(http.MethodPost, "/v1/session/authorize", nil)
	if got := HostCookieValues(r); len(got) != 0 {
		t.Fatalf("no cookie: %v", got)
	}
	r.Header.Add("Cookie", "other=1; mf_host_session=a")
	r.Header.Add("Cookie", "mf_host_session=b")
	if got := HostCookieValues(r); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("values = %v, want [a b]", got)
	}
}
