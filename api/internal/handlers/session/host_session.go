package session

import (
	"context"
	"errors"
	"net/http"

	"github.com/moduleforge/core-api/apiresp"
	localauth "github.com/moduleforge/mod-users/api/internal/auth"
	svc "github.com/moduleforge/mod-users/api/internal/service"
)

// gateKind selects which endpoint hostSessionGate guards.
type gateKind int

const (
	// gateAuthorize guards POST /v1/session/authorize: the request checks
	// apply to every request.
	gateAuthorize gateKind = iota
	// gateLogout guards POST /v1/session/logout: the request checks apply to
	// a request carrying the host cookie (a client SPA's logout is a
	// non-credentialed CORS bearer call that carries none).
	gateLogout
)

// cookieSessionKey keys the host session a host cookie resolved on the
// request context.
type cookieSessionKey struct{}

func withCookieSession(ctx context.Context, hs svc.HostCookieSession) context.Context {
	return context.WithValue(ctx, cookieSessionKey{}, hs)
}

// cookieSessionFromContext returns the host session hostSessionGate resolved
// from the host cookie, when the request authenticated with it.
func cookieSessionFromContext(ctx context.Context) (svc.HostCookieSession, bool) {
	hs, ok := ctx.Value(cookieSessionKey{}).(svc.HostCookieSession)
	return hs, ok
}

// requireBearer authenticates the request's bearer token with the handler's
// authenticator (the session-route variant, which also accepts a registered
// client app's audience). Without an authenticator the caller has installed
// the Identity; a request without one is refused by identity (500).
func (h *SessionHandler) requireBearer(next http.Handler) http.Handler {
	if h.authn == nil {
		return next
	}
	return localauth.NewRequireSessionAuth(h.authn)(next)
}

// requireAuthorizeBearer is requireBearer for the authorize gate: every
// verification failure is 401 unauthenticated.
func (h *SessionHandler) requireAuthorizeBearer(next http.Handler) http.Handler {
	if h.authn == nil {
		return next
	}
	return localauth.NewRequireAuthorizeBearerAuth(h.authn)(next)
}

// hostSessionGate is the authentication of the two endpoints that read the
// host cookie, POST /v1/session/authorize and POST /v1/session/logout, and of
// no other route.
//
//  1. The request checks (localauth.PassesHostRequestChecks) run first, before any
//     authentication: on every authorize request, and on a logout request
//     carrying the host cookie. A failure is 403 forbidden; no bearer is
//     verified and no cookie is read.
//  2. A request presenting a bearer (an Authorization header) authenticates
//     with it alone; a bearer that fails verification is 401 (unauthenticated on
//     authorize, the shared codes on logout) and never falls back to the
//     cookie.
//  3. Otherwise a request carrying exactly one host cookie authenticates with
//     the live host session it resolves. More than one host cookie, or one
//     that resolves no live host session, is 401 unauthenticated.
//  4. A request with neither is 401: unauthenticated on authorize, the
//     missing-bearer refusal on logout.
//
// A logout presenting a bearer and more than one host cookie is 401 too: it
// reads the cookie to decide whether to clear it.
func (h *SessionHandler) hostSessionGate(kind gateKind) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		bearer := h.requireBearer(next)
		if kind == gateAuthorize {
			bearer = h.requireAuthorizeBearer(next)
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if kind == gateAuthorize {
				w.Header().Set("Cache-Control", "no-store")
			}
			cookies := localauth.HostCookieValues(r)
			if kind == gateAuthorize || len(cookies) > 0 {
				if !localauth.PassesHostRequestChecks(r, h.sessions.HostCookieSettings().HostOrigin) {
					apiresp.WriteError(w, r, apiresp.ErrForbidden)
					return
				}
			}
			_, installed := localauth.IdentityFromContext(r.Context())
			hasBearer := installed || len(r.Header.Values("Authorization")) > 0
			if kind == gateAuthorize && !hasBearer && len(cookies) == 0 {
				// No host session at all: the host GUI shows its sign-in.
				apiresp.WriteError(w, r, apiresp.ErrUnauthenticated)
				return
			}
			if hasBearer || len(cookies) == 0 {
				if kind == gateLogout && len(cookies) > 1 {
					apiresp.WriteError(w, r, apiresp.ErrUnauthenticated)
					return
				}
				bearer.ServeHTTP(w, r)
				return
			}
			if len(cookies) > 1 {
				apiresp.WriteError(w, r, apiresp.ErrUnauthenticated)
				return
			}
			hs, err := h.sessions.ResolveHostCookie(r.Context(), cookies[0])
			if err != nil {
				if errors.Is(err, svc.ErrHostCookieUnresolved) {
					apiresp.WriteError(w, r, apiresp.ErrUnauthenticated)
					return
				}
				writeError(w, r, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(withCookieSession(r.Context(), hs)))
		})
	}
}
