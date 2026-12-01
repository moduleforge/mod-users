package session

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/moduleforge/core-api/apiresp"
	localauth "github.com/moduleforge/mod-users/api/internal/auth"
	"github.com/moduleforge/mod-users/api/internal/server"
	svc "github.com/moduleforge/mod-users/api/internal/service"
)

// Bounds of the authorize request.
const (
	// maxAuthorizeBody caps the authorize request body.
	maxAuthorizeBody = 8 << 10
	// maxStateLen bounds the opaque state value the client round-trips.
	maxStateLen = 512
	// maxClientIDLen bounds client_id (an app slug).
	maxClientIDLen = 128
	// maxRedirectOriginLen bounds redirect_origin.
	maxRedirectOriginLen = 2048
	// codeChallengeMethodS256 is the only PKCE method authorize accepts.
	codeChallengeMethodS256 = "S256"
)

// codeRateLimited is the top-level error code of a refusal by a rate limit
// (HTTP 429).
const codeRateLimited = "rate_limited"

// authorizeRequest is the body of POST /v1/session/authorize.
type authorizeRequest struct {
	// ClientID is the client app's slug.
	ClientID string `json:"client_id"`
	// CodeChallenge is the client tab's PKCE challenge (S256, 43 base64url
	// characters).
	CodeChallenge string `json:"code_challenge"`
	// CodeChallengeMethod must be S256.
	CodeChallengeMethod string `json:"code_challenge_method"`
	// State is the client's opaque anti-forgery value, returned verbatim in
	// the redirect fragment and never interpreted.
	State string `json:"state"`
	// RedirectOrigin optionally names the registered origin of the client app
	// that receives the code; required when the app registered several.
	RedirectOrigin string `json:"redirect_origin,omitempty"`
	// Confirm is the host cookie path's confirmation: a cookie-authenticated
	// call without it answers the account to confirm and issues no code. A
	// bearer-authenticated call ignores it.
	Confirm bool `json:"confirm,omitempty"`
}

// Validate checks the request's shape (apiresp.Validator).
func (r *authorizeRequest) Validate() []apiresp.FieldError {
	var out []apiresp.FieldError
	add := func(field, code, msg string) {
		out = append(out, apiresp.FieldError{Field: field, Code: code, Message: msg})
	}
	switch {
	case strings.TrimSpace(r.ClientID) == "":
		add("client_id", "users.client_id_required", "client_id is required")
	case len(r.ClientID) > maxClientIDLen:
		add("client_id", "users.client_id_invalid", "client_id is too long")
	}
	switch {
	case r.CodeChallenge == "":
		add("code_challenge", "users.code_challenge_required", "code_challenge is required")
	case !localauth.ValidHandoffChallenge(r.CodeChallenge):
		add("code_challenge", "users.code_challenge_invalid", "code_challenge must be 43 base64url characters (an S256 challenge)")
	}
	if r.CodeChallengeMethod != codeChallengeMethodS256 {
		add("code_challenge_method", "users.code_challenge_method_invalid", "code_challenge_method must be S256")
	}
	switch {
	case r.State == "":
		add("state", "users.state_required", "state is required")
	case len(r.State) > maxStateLen:
		add("state", "users.state_invalid", "state is too long")
	}
	if len(r.RedirectOrigin) > maxRedirectOriginLen {
		add("redirect_origin", "users.redirect_origin_invalid", "redirect_origin is too long")
	}
	return out
}

// authorizeResponse is the answer of POST /v1/session/authorize.
type authorizeResponse struct {
	// RedirectURL is <registered origin>/auth/callback#code=<code>&state=<state>.
	RedirectURL string `json:"redirect_url"`
}

// Authorize handles POST /v1/session/authorize: it delegates the caller's
// host session to the registered client app client_id and answers the URL the
// host GUI navigates to, which carries a 60-second, single-use, PKCE-bound
// code in its fragment. The caller's session must be a live host session (not
// delegated, not an impersonation, with the host's own audience; a token
// carrying a registered client app's audience is refused here even though the
// session routes authenticate it). The redirect target is built only from the
// app's registered origins.
//
// The caller is a bearer token or, when none is presented, the host cookie
// (hostSessionGate, which also runs the request checks before either). On the
// cookie path a request without confirm: true runs every check and answers
// 200 {confirmation_required: true, account, client_app} with no code; the
// host GUI asks the user to confirm and re-posts with confirm: true, which
// runs every check again and issues the code. The bearer path ignores
// confirm.
//
// Order: 403 (request checks), 401 (no or dead session), 400 (request
// shape), 429 (the per-session limit, counted on every call), then the 403
// refusals: users.delegation_not_allowed, users.client_not_registered (an
// unknown, archived or origin-less app, or an unregistered redirect_origin,
// answered identically) and users.app_login_not_granted; the step-up action
// when the app's gate needs a fresher authentication. Every answer carries
// Cache-Control: no-store, and no error carries a redirect_url or a code.
func (h *SessionHandler) Authorize(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var (
		sessionID      int64
		acting         uuid.UUID
		clientAudience bool
	)
	hs, viaCookie := cookieSessionFromContext(r.Context())
	if viaCookie {
		sessionID = hs.SessionID
	} else {
		id, ok := identity(w, r)
		if !ok {
			return
		}
		sessionID, acting, clientAudience = id.SessionID, id.ProfileUUID, id.ClientAudience
	}
	// Every call counts toward the limit, refused ones included.
	allowed := h.sessions.AllowAuthorize(sessionID)
	var req authorizeRequest
	if !server.Decode(w, r, &req, apiresp.WithMaxBytes(maxAuthorizeBody)) {
		return
	}
	if !allowed {
		apiresp.WriteJSON(w, http.StatusTooManyRequests, apiresp.Envelope{Error: apiresp.ErrorBody{
			Code: codeRateLimited, Message: "too many authorize requests; try again shortly",
		}})
		return
	}
	if clientAudience {
		// A registered client app's token authenticates on the session routes
		// but never delegates: authorize is for host-audience sessions only.
		writeError(w, r, svc.ErrDelegationNotAllowed)
		return
	}
	in := svc.DelegateInput{
		ParentSessionID:   sessionID,
		ClientAppSlug:     req.ClientID,
		CodeChallenge:     req.CodeChallenge,
		RedirectOrigin:    req.RedirectOrigin,
		ActingProfileUUID: acting,
	}
	if viaCookie && !req.Confirm {
		conf, err := h.sessions.AuthorizePreview(r.Context(), in)
		if err != nil {
			writeAuthorizeError(w, r, err)
			return
		}
		apiresp.WriteJSON(w, http.StatusOK, conf)
		return
	}
	out, err := h.sessions.Authorize(r.Context(), in)
	if err != nil {
		writeAuthorizeError(w, r, err)
		return
	}
	fragment := url.Values{"code": {out.Code}, "state": {req.State}}.Encode()
	apiresp.WriteJSON(w, http.StatusOK, authorizeResponse{
		RedirectURL: out.RedirectOrigin + svc.ClientCallbackPath + "#" + fragment,
	})
}

// writeAuthorizeError renders an authorize refusal. The invite-only gate's
// refusal takes the authorize contract's shape (403 forbidden with detail
// users.app_login_not_granted); every other error renders as on the other
// session routes.
func writeAuthorizeError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, svc.ErrAppLoginNotGranted) {
		apiresp.WriteJSON(w, http.StatusForbidden, apiresp.Envelope{Error: apiresp.ErrorBody{
			Code: "forbidden", Message: "this account is not granted sign-in to the app",
			Details: []apiresp.FieldError{{
				Field: "client_id", Code: svc.CodeAppLoginNotGranted, Message: "this account is not granted sign-in to the app",
			}},
		}})
		return
	}
	writeError(w, r, err)
}
