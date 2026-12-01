package auth

import (
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/moduleforge/mod-users/api/internal/config"
)

// HostCookieName is the name of the host cookie: an opaque reference to a
// live host session that only POST /v1/session/authorize and POST
// /v1/session/logout read.
const HostCookieName = "mf_host_session"

// The two endpoints the host cookie is scoped to. The host mounts no route
// beneath either, so each Path reaches exactly one endpoint.
const (
	hostCookieAuthorizePath = "/v1/session/authorize"
	hostCookieLogoutPath    = "/v1/session/logout"
	// apiPathMarker is the first segment of every API path; whatever the
	// request path carries before it is the public mount prefix.
	apiPathMarker = "/v1/"
)

// HostCookiePaths returns the two Path values of the host cookie: the
// authorize and the logout endpoint under the public base path.
//
// When basePath (USERS_COOKIE_PATH) is non-empty and valid it is the base,
// exactly as for the oidc_state cookie. Otherwise the base is the request's
// own mount prefix, everything before the first "/v1/" segment of its path,
// when that prefix is itself a valid base path, and the root otherwise. Every
// route that sets or clears the cookie is under "/v1/", so the set (a sign-in
// route) and the clear (logout) derive the same base.
func HostCookiePaths(r *http.Request, basePath string) [2]string {
	base := hostCookieBase(r, basePath)
	return [2]string{base + hostCookieAuthorizePath, base + hostCookieLogoutPath}
}

func hostCookieBase(r *http.Request, basePath string) string {
	if basePath != "" && config.ValidateCookieBasePath(basePath) == nil {
		return basePath
	}
	if r == nil || r.URL == nil {
		return ""
	}
	i := strings.Index(r.URL.Path, apiPathMarker)
	if i <= 0 {
		return ""
	}
	prefix := r.URL.Path[:i]
	if config.ValidateCookieBasePath(prefix) != nil {
		return ""
	}
	return prefix
}

// hostCookie builds one of the two host cookies. It is HttpOnly, Secure
// (browsers treat localhost and *.localhost as secure contexts, so it holds on
// a local http front door too), SameSite=Strict and host-only: it never
// carries a Domain attribute.
func hostCookie(path, value string, maxAge int, expires time.Time) *http.Cookie {
	return &http.Cookie{
		Name:     HostCookieName,
		Value:    value,
		Path:     path,
		MaxAge:   maxAge,
		Expires:  expires,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	}
}

// SetHostCookie sets the host cookie with value on both of its paths, living
// until expires (the host session's expires_at) and not past it. A value that
// has already expired at now sets nothing.
func SetHostCookie(w http.ResponseWriter, r *http.Request, basePath, value string, expires, now time.Time) {
	maxAge := int(expires.Sub(now) / time.Second)
	if value == "" || maxAge <= 0 {
		return
	}
	for _, p := range HostCookiePaths(r, basePath) {
		http.SetCookie(w, hostCookie(p, value, maxAge, expires.UTC()))
	}
}

// SetIssuedHostCookie sets a host cookie a sign-in issued (value, expiry and
// base path as the service issued them) when r passes the host cookie's
// request checks against the host origin the cookie carries. nil, or a
// request that fails the checks, sets nothing: the sign-in still answers its
// token response, and only a same-origin JSON call from the host GUI gets the
// cookie.
func SetIssuedHostCookie(w http.ResponseWriter, r *http.Request, c *IssuedHostCookie) {
	if c == nil || !PassesHostRequestChecks(r, c.HostOrigin) {
		return
	}
	SetHostCookie(w, r, c.BasePath, c.Value, c.ExpiresAt, time.Now())
}

// IssuedHostCookie is a host cookie value a sign-in issued for its new host
// session, with the host's own origin the request checks compare Origin
// against.
type IssuedHostCookie struct {
	Value      string
	ExpiresAt  time.Time
	BasePath   string
	HostOrigin string
}

// secFetchSiteHeader is the Fetch Metadata request header naming the
// relation between the request's initiator and its target.
const secFetchSiteHeader = "Sec-Fetch-Site"

// PassesHostRequestChecks reports whether r passes the host cookie's request
// checks: the request is same-origin (Sec-Fetch-Site is exactly
// "same-origin", or, when the header is absent, Origin equals hostOrigin, the
// host's own origin; an absent or "null" Origin fails, and so does an empty
// hostOrigin) and its content type is application/json. The checks fail
// closed: a repeated header fails. The session gate applies them before it
// reads the cookie, and every sign-in applies them before it sets one.
func PassesHostRequestChecks(r *http.Request, hostOrigin string) bool {
	if r == nil {
		return false
	}
	if site, present := r.Header[http.CanonicalHeaderKey(secFetchSiteHeader)]; present {
		if len(site) != 1 || site[0] != "same-origin" {
			return false
		}
	} else {
		origin := r.Header.Values("Origin")
		if len(origin) != 1 || origin[0] == "" || origin[0] == "null" || hostOrigin == "" || origin[0] != hostOrigin {
			return false
		}
	}
	ct := r.Header.Values("Content-Type")
	if len(ct) != 1 {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(ct[0])
	return err == nil && mediaType == "application/json"
}

// ClearHostCookie expires the host cookie on both of its paths, with the
// attributes it was set with (Max-Age=0).
func ClearHostCookie(w http.ResponseWriter, r *http.Request, basePath string) {
	for _, p := range HostCookiePaths(r, basePath) {
		// MaxAge < 0 renders as Max-Age=0.
		http.SetCookie(w, hostCookie(p, "", -1, time.Unix(0, 0).UTC()))
	}
}

// HostCookieValues returns the value of every host cookie the request
// carries, in order. More than one means a cookie the host did not set rides
// beside its own (for example one set for a parent domain), and the caller
// resolves none.
func HostCookieValues(r *http.Request) []string {
	var out []string
	for _, c := range r.Cookies() {
		if c.Name == HostCookieName {
			out = append(out, c.Value)
		}
	}
	return out
}
