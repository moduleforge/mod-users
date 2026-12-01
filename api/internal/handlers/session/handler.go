// Package session provides the HTTP handlers of the /v1/session route group:
// the caller's own session, profile switch, fork (a refresh lineage for a new
// tab), step-up, logout, and authorize (delegating the caller's host session
// to a registered client app). RegisterSessionRoutes authenticates every
// route itself: a bearer token through the authenticator's session-route
// variant (which also accepts a registered client app's audience), and on
// authorize and logout alone, the host cookie when no bearer is presented.
// Every handler acts on the caller's own session only; no route takes another
// session's id.
package session

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/moduleforge/core-api/apiresp"
	localauth "github.com/moduleforge/mod-users/api/internal/auth"
	"github.com/moduleforge/mod-users/api/internal/config"
	"github.com/moduleforge/mod-users/api/internal/server"
	svc "github.com/moduleforge/mod-users/api/internal/service"
)

// SessionHandler serves the /v1/session routes. Construct it with
// NewSessionHandler.
type SessionHandler struct {
	sessions *svc.SessionService
	// remote is the authorization host this deployment delegates sign-in to,
	// nil when the deployment is its own host. Session operations belong to
	// the host, so a client app mounts none (see RegisterSessionRoutes).
	remote *config.RemoteHost
	// authn authenticates bearer tokens on every route. When nil, the caller
	// installs the Identity on the request context itself, and a request
	// without one is refused (500).
	authn *localauth.Authenticator
}

// NewSessionHandler constructs the /v1/session handler over the session
// service. remote is the deployment's authorization host
// (config.AuthConfig.RemoteHost), nil when the deployment is its own host.
// authn authenticates the bearer tokens of the routes (see
// RegisterSessionRoutes).
func NewSessionHandler(sessions *svc.SessionService, remote *config.RemoteHost, authn *localauth.Authenticator) *SessionHandler {
	return &SessionHandler{sessions: sessions, remote: remote, authn: authn}
}

// StepUpStarter is the OIDC handler's start of the step-up flow, mounted on
// POST /step-up/oidc/{provider}/start.
type StepUpStarter interface {
	StepUpStart(w http.ResponseWriter, r *http.Request)
}

// RegisterSessionRoutes mounts the /v1/session routes onto r and
// authenticates them itself, so the caller applies no authentication
// middleware. Every route but authorize and logout requires a bearer token
// (auth.NewRequireSessionAuth over the handler's authenticator). Authorize
// and logout run the host cookie's request checks and then accept a bearer
// token or, when none is presented, the host cookie (hostSessionGate). stepUp
// serves the OIDC step-up start and may be nil (an untyped nil) when OIDC is
// not wired, in which case that route is not mounted.
//
// A client app (a handler constructed with a remote authorization host)
// mounts no route: every session operation is performed against the host, so
// each path answers 404 there.
func RegisterSessionRoutes(r chi.Router, h *SessionHandler, stepUp StepUpStarter) {
	if h.remote != nil {
		return
	}
	r.Group(func(r chi.Router) {
		r.Use(h.requireBearer)
		r.Get("/", h.Current)
		r.Post("/switch", h.Switch)
		r.Post("/fork", h.Fork)
		r.Post("/step-up/password", h.StepUpPassword)
		r.Post("/step-up/email-code/request", h.StepUpEmailCodeRequest)
		r.Post("/step-up/email-code/verify", h.StepUpEmailCodeVerify)
		if stepUp != nil {
			r.Post("/step-up/oidc/{provider}/start", stepUp.StepUpStart)
		}
	})
	r.With(h.hostSessionGate(gateAuthorize)).Post("/authorize", h.Authorize)
	r.With(h.hostSessionGate(gateLogout)).Post("/logout", h.Logout)
}

// writeError renders err: a service.AuthError with its own code and status,
// anything else through apiresp.WriteError (sentinels, field errors and the
// users.step_up_required action-required envelope).
func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var ae *svc.AuthError
	if errors.As(err, &ae) {
		apiresp.WriteJSON(w, ae.Status, ae.Envelope())
		return
	}
	apiresp.WriteError(w, r, err)
}

// identity returns the caller's Identity, writing the refusal and returning
// false when there is none (500: mounted outside the authentication
// middleware) or it carries no session (403).
func identity(w http.ResponseWriter, r *http.Request) (*localauth.Identity, bool) {
	id, ok := localauth.IdentityFromContext(r.Context())
	if !ok {
		apiresp.WriteError(w, r, errors.New("session routes mounted outside RequireAuth"))
		return nil, false
	}
	if id.SessionID == 0 {
		// A client-credentials caller: the session routes act on an
		// interactive session only.
		apiresp.WriteError(w, r, apiresp.ErrForbidden)
		return nil, false
	}
	return id, true
}

// decodeOptional decodes an optional JSON body: an empty body leaves v as
// is. It reports false after writing the 400 for a malformed body.
func decodeOptional(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Body == nil || r.ContentLength == 0 {
		return true
	}
	return server.Decode(w, r, v)
}

// Current handles GET /v1/session: the caller's session, the profile its
// token acts as, and the principal's profiles with their availability.
func (h *SessionHandler) Current(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	info, err := h.sessions.Current(r.Context(), id.SessionID, id.ProfileUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	apiresp.WriteJSON(w, http.StatusOK, info)
}

// switchRequest is the body for POST /v1/session/switch.
type switchRequest struct {
	ProfileUUID string `json:"profile_uuid"`
}

// Switch handles POST /v1/session/switch: a new access token acting as
// profile_uuid for the same session, with no session write and no refresh
// token. An unavailable profile is 401 users.profile_unavailable (403
// users.app_login_not_granted for the invite-only app gate).
func (h *SessionHandler) Switch(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var req switchRequest
	if !server.Decode(w, r, &req) {
		return
	}
	profileUUID, err := requiredUUID("profile_uuid", req.ProfileUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.sessions.Switch(r.Context(), id.SessionID, profileUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	apiresp.WriteJSON(w, http.StatusOK, resp)
}

// Fork handles POST /v1/session/fork: a new refresh lineage for the caller's
// session (a new tab), returned with an access token acting as the caller's
// current profile. The body is ignored.
func (h *SessionHandler) Fork(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	resp, err := h.sessions.Fork(r.Context(), id.SessionID, id.ProfileUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	apiresp.WriteJSON(w, http.StatusOK, resp)
}

// stepUpPasswordRequest is the body for POST /v1/session/step-up/password.
type stepUpPasswordRequest struct {
	Password string `json:"password"`
}

// StepUpPassword handles POST /v1/session/step-up/password: re-verifies a
// password of the caller, raises the session's acr as the factors allow, sets
// auth_time to now and returns a fresh access token (no refresh token). Any
// refusal is the 409 users.step_up_required action.
func (h *SessionHandler) StepUpPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var req stepUpPasswordRequest
	if !server.Decode(w, r, &req) {
		return
	}
	if req.Password == "" {
		apiresp.WriteError(w, r, apiresp.InvalidInput(apiresp.FieldError{
			Field: "password", Code: "users.password_required", Message: "password is required",
		}))
		return
	}
	resp, err := h.sessions.StepUpPassword(r.Context(), id.SessionID, id.ProfileUUID, req.Password)
	if err != nil {
		writeError(w, r, err)
		return
	}
	apiresp.WriteJSON(w, http.StatusOK, resp)
}

// stepUpCodeRequest is the body for POST /v1/session/step-up/email-code/request.
type stepUpCodeRequest struct {
	// Email optionally selects one of the caller's email identifiers; the
	// primary email otherwise.
	Email string `json:"email"`
}

// StepUpEmailCodeRequest handles POST /v1/session/step-up/email-code/request:
// emails a step-up code bound to the session (204; a request inside the
// cooldown sends nothing). No email credential to send to is the 409
// users.step_up_required action.
func (h *SessionHandler) StepUpEmailCodeRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var req stepUpCodeRequest
	if !decodeOptional(w, r, &req) {
		return
	}
	if err := h.sessions.StepUpEmailCodeRequest(r.Context(), id.SessionID, req.Email); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// stepUpCodeVerifyRequest is the body for POST /v1/session/step-up/email-code/verify.
type stepUpCodeVerifyRequest struct {
	Code  string `json:"code"`
	Email string `json:"email"`
}

// StepUpEmailCodeVerify handles POST /v1/session/step-up/email-code/verify:
// verifies the step-up code, adds the email credential as a factor and
// returns a fresh access token, as StepUpPassword does.
func (h *SessionHandler) StepUpEmailCodeVerify(w http.ResponseWriter, r *http.Request) {
	id, ok := identity(w, r)
	if !ok {
		return
	}
	var req stepUpCodeVerifyRequest
	if !server.Decode(w, r, &req) {
		return
	}
	if req.Code == "" {
		apiresp.WriteError(w, r, apiresp.InvalidInput(apiresp.FieldError{
			Field: "code", Code: "users.code_required", Message: "code is required",
		}))
		return
	}
	resp, err := h.sessions.StepUpEmailCodeVerify(r.Context(), id.SessionID, id.ProfileUUID, req.Email, req.Code)
	if err != nil {
		writeError(w, r, err)
		return
	}
	apiresp.WriteJSON(w, http.StatusOK, resp)
}

// Logout handles POST /v1/session/logout: revokes one session (revoke_reason
// logout), its refresh lineages and the sessions delegated from it. 204. The
// body is ignored.
//
// A bearer logout ends the bearer's session, and clears the host cookie (on
// both of its paths) only when the cookie the request carries resolves that
// same session; any other cookie, and the session it resolves, are left
// alone. A logout carrying only the host cookie (hostSessionGate resolved it)
// ends the session the cookie resolves and clears the cookie.
func (h *SessionHandler) Logout(w http.ResponseWriter, r *http.Request) {
	if hs, ok := cookieSessionFromContext(r.Context()); ok {
		if err := h.sessions.LogoutHostCookieSession(r.Context(), hs); err != nil {
			writeError(w, r, err)
			return
		}
		localauth.ClearHostCookie(w, r, h.sessions.HostCookieSettings().BasePath)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	id, ok := identity(w, r)
	if !ok {
		return
	}
	clearCookie := false
	if values := localauth.HostCookieValues(r); len(values) == 1 {
		// Resolved before the logout ends the session it may name.
		hs, err := h.sessions.ResolveHostCookie(r.Context(), values[0])
		switch {
		case err == nil:
			clearCookie = hs.SessionID == id.SessionID
		case !errors.Is(err, svc.ErrHostCookieUnresolved):
			writeError(w, r, err)
			return
		}
	}
	if err := h.sessions.Logout(r.Context(), id.SessionID); err != nil {
		writeError(w, r, err)
		return
	}
	if clearCookie {
		localauth.ClearHostCookie(w, r, h.sessions.HostCookieSettings().BasePath)
	}
	w.WriteHeader(http.StatusNoContent)
}

// requiredUUID parses a required uuid field.
func requiredUUID(field, value string) (uuid.UUID, error) {
	if value == "" {
		return uuid.Nil, apiresp.InvalidInput(apiresp.FieldError{
			Field: field, Code: "users." + field + "_required", Message: field + " is required",
		})
	}
	id, err := uuid.Parse(value)
	if err != nil {
		return uuid.Nil, apiresp.InvalidInput(apiresp.FieldError{
			Field: field, Code: "users." + field + "_invalid", Message: field + " must be a uuid",
		})
	}
	return id, nil
}
