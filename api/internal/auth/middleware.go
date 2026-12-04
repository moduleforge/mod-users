package auth

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/moduleforge/core-api/apiresp"
	"github.com/moduleforge/mod-users/api/internal/server"
)

// writeAuthError maps an Authenticate error to its HTTP response:
//
//	ErrNoAuthHeader  401 unauthorized (missing or malformed header)
//	ErrInvalidToken  401 unauthorized
//	*NotLiveError    401 users.session_revoked, or 401
//	                 users.profile_unavailable with the lock reason in details
//	step-up refusal  409 users.step_up_required (the invite-only app gate's
//	                 `login` operation requires stronger or fresher factors)
//	anything else    500 internal_error (logged)
func writeAuthError(w http.ResponseWriter, r *http.Request, err error) {
	var notLive *NotLiveError
	switch {
	case errors.Is(err, ErrNoAuthHeader):
		if r.Header.Get("Authorization") == "" {
			server.Error(w, http.StatusUnauthorized, "unauthorized", "missing Authorization header")
		} else {
			server.Error(w, http.StatusUnauthorized, "unauthorized", "invalid Authorization header format")
		}
	case errors.Is(err, ErrInvalidToken):
		server.Error(w, http.StatusUnauthorized, "unauthorized", "invalid or expired token")
	case errors.As(err, &notLive):
		if notLive.Code() == CodeSessionRevoked {
			server.Error(w, http.StatusUnauthorized, CodeSessionRevoked, "the session is no longer active; sign in again")
			return
		}
		server.ErrorWithDetails(w, http.StatusUnauthorized, CodeProfileUnavailable,
			"the profile is not available to this session",
			[]apiresp.FieldError{{
				Field:   "profile",
				Code:    notLive.LockReason(),
				Message: "profile unavailable: " + notLive.LockReason(),
			}})
	case isStepUpRequired(err):
		apiresp.WriteError(w, r, err)
	default:
		slog.ErrorContext(r.Context(), "authentication error", "error", err)
		server.Error(w, http.StatusInternalServerError, "internal_error", "failed to authenticate request")
	}
}

// NewRequireAuth returns middleware that authenticates the bearer token with
// a, answers 401 unless the session or credential and its profile are live,
// and otherwise installs the Identity and its opctx.AuthContext on the
// request context.
func NewRequireAuth(a *Authenticator) func(http.Handler) http.Handler {
	if a == nil {
		panic("auth: NewRequireAuth: authenticator must not be nil")
	}
	return requireAuth(a.Authenticate)
}

// NewRequireSessionAuth is NewRequireAuth for the session routes
// (/v1/session): on an authorization host it also accepts a bearer carrying a
// registered client app's audience (Authenticator.AuthenticateSessionRoute),
// which acts only on its own session; every other route refuses such a token.
func NewRequireSessionAuth(a *Authenticator) func(http.Handler) http.Handler {
	if a == nil {
		panic("auth: NewRequireSessionAuth: authenticator must not be nil")
	}
	return requireAuth(a.AuthenticateSessionRoute)
}

// IsVerificationFailure reports whether err is a bearer that failed
// verification: a missing or malformed Authorization value
// (ErrNoAuthHeader), an invalid, expired or wrong-audience token
// (ErrInvalidToken), or a session or profile that is not live
// (*NotLiveError). A step-up refusal and an internal error are not.
func IsVerificationFailure(err error) bool {
	var notLive *NotLiveError
	return errors.Is(err, ErrNoAuthHeader) || errors.Is(err, ErrInvalidToken) || errors.As(err, &notLive)
}

// writeAuthorizeBearerError is the error rendering of the authorize gate's
// bearer branch: every verification failure is 401 unauthenticated, with no
// details; a step-up refusal and an internal error render as writeAuthError
// renders them.
func writeAuthorizeBearerError(w http.ResponseWriter, r *http.Request, err error) {
	if IsVerificationFailure(err) {
		apiresp.WriteError(w, r, apiresp.ErrUnauthenticated)
		return
	}
	writeAuthError(w, r, err)
}

// NewRequireAuthorizeBearerAuth is NewRequireSessionAuth for the bearer
// branch of POST /v1/session/authorize: a bearer that fails verification, for
// whatever reason, answers 401 unauthenticated (see IsVerificationFailure).
func NewRequireAuthorizeBearerAuth(a *Authenticator) func(http.Handler) http.Handler {
	if a == nil {
		panic("auth: NewRequireAuthorizeBearerAuth: authenticator must not be nil")
	}
	return requireAuthWith(a.AuthenticateSessionRoute, writeAuthorizeBearerError)
}

func requireAuth(authenticate func(*http.Request) (*Identity, error)) func(http.Handler) http.Handler {
	return requireAuthWith(authenticate, writeAuthError)
}

func requireAuthWith(authenticate func(*http.Request) (*Identity, error), onError func(http.ResponseWriter, *http.Request, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, err := authenticate(r)
			if err != nil {
				onError(w, r, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), id)))
		})
	}
}
