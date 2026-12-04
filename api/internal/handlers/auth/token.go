package auth

import (
	"errors"
	"net/http"

	"github.com/moduleforge/core-api/apiresp"
	localauth "github.com/moduleforge/mod-users/api/internal/auth"
	"github.com/moduleforge/mod-users/api/internal/server"
	svc "github.com/moduleforge/mod-users/api/internal/service"
)

// Grant types of POST /v1/auth/token.
const (
	grantRefreshToken      = "refresh_token"
	grantClientCredentials = "client_credentials"
)

// tokenRequest is the JSON body for POST /v1/auth/token.
type tokenRequest struct {
	GrantType string `json:"grant_type"`
	// refresh_token grant.
	RefreshToken string `json:"refresh_token"`
	// ProfileUUID is required for refresh_token and optional for
	// client_credentials.
	ProfileUUID string `json:"profile_uuid"`
	// client_credentials grant.
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	// App optionally names a client-credentials token's audience app.
	App string `json:"app"`
}

// Token handles POST /v1/auth/token.
//
// grant_type=refresh_token (refresh_token, profile_uuid): rotates the tab's
// refresh token and issues an access token for the named profile after
// re-running its availability. A reused token revokes the whole session (401
// users.refresh_reuse); an unknown or expired token, or a dead session, is
// 401 users.session_revoked; an unavailable profile is 401
// users.profile_unavailable (the token stays usable).
//
// grant_type=client_credentials (client_id, client_secret, optional
// profile_uuid and app): issues a cid token for an API key, with no session
// and no refresh token. Bad credentials are 401 users.invalid_credentials.
//
// Rate limits: every call counts toward the client IP's AUTH_TOKEN_RATE_LIMIT,
// refused ones included; over it, a decodable body is refused with 429
// rate_limited and a Retry-After of that limit's delay, before the grant type
// is read. A refresh whose lineage is over AUTH_REFRESH_FAILURE_LIMIT is 429
// rate_limited with no Retry-After. Neither refusal writes any state.
func (h *Handler) Token(w http.ResponseWriter, r *http.Request) {
	allowed, retryAfter := h.sessions.AllowToken(h.sessions.ClientIP(r))
	var req tokenRequest
	if !server.Decode(w, r, &req) {
		return
	}
	if !allowed {
		apiresp.WriteError(w, r, apiresp.RateLimited(retryAfter))
		return
	}
	switch req.GrantType {
	case grantRefreshToken:
		h.refreshGrant(w, r, req)
	case grantClientCredentials:
		h.clientCredentialsGrant(w, r, req)
	case "":
		apiresp.WriteError(w, r, apiresp.InvalidInput(required([2]string{"grant_type", ""})...))
	default:
		apiresp.WriteError(w, r, apiresp.InvalidInput(apiresp.FieldError{
			Field: "grant_type", Code: "users.grant_type_unsupported", Message: "unsupported grant_type",
		}))
	}
}

func (h *Handler) refreshGrant(w http.ResponseWriter, r *http.Request, req tokenRequest) {
	if details := required(
		[2]string{"refresh_token", req.RefreshToken},
		[2]string{"profile_uuid", req.ProfileUUID},
	); len(details) > 0 {
		apiresp.WriteError(w, r, apiresp.InvalidInput(details...))
		return
	}
	profileUUID, err := parseOptionalUUID("profile_uuid", req.ProfileUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.sessions.Refresh(r.Context(), req.RefreshToken, profileUUID)
	if errors.Is(err, svc.ErrRefreshLineageLimited) {
		// Only the client-IP limit reports a delay.
		apiresp.WriteError(w, r, apiresp.RateLimited(0))
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	apiresp.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) clientCredentialsGrant(w http.ResponseWriter, r *http.Request, req tokenRequest) {
	if details := required(
		[2]string{"client_id", req.ClientID},
		[2]string{"client_secret", req.ClientSecret},
	); len(details) > 0 {
		apiresp.WriteError(w, r, apiresp.InvalidInput(details...))
		return
	}
	profileUUID, err := parseOptionalUUID("profile_uuid", req.ProfileUUID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	resp, err := h.sessions.ClientCredentials(r.Context(), svc.ClientCredentialsInput{
		ClientID: req.ClientID, ClientSecret: req.ClientSecret, ProfileUUID: profileUUID, AppSlug: req.App,
	})
	if err != nil {
		writeError(w, r, err)
		return
	}
	apiresp.WriteJSON(w, http.StatusOK, resp)
}

// handoffRequest is the body for POST /v1/auth/handoff.
type handoffRequest struct {
	Code     string `json:"code"`
	Verifier string `json:"verifier"`
}

// Handoff handles POST /v1/auth/handoff: it exchanges a one-time
// login_handoff code for the token response, once. The code comes from an OIDC
// callback redirect (#handoff=<code>, a host session) or from POST
// /v1/session/authorize (#code=<code>, a delegated child session of a client
// app). The request must carry the verifier whose challenge the browser
// committed to; a missing verifier is 400, is refused before the code is read
// and leaves the code alone, and a spent, expired or unknown code or a wrong
// verifier is 401 users.invalid_credentials. Every redemption that reaches a
// matching code spends it, whatever the outcome: a wrong verifier, a revoked
// session or parent (users.session_revoked), a refused profile or app gate
// (users.profile_unavailable), a step-up demand, or success. Only an internal
// error leaves the code usable. A delegated code without a usable profile is
// refused with users.profile_unavailable.
//
// Rate limits: every call counts toward the client IP's
// AUTH_HANDOFF_RATE_LIMIT, refused ones included; over it, a decodable body
// is refused with 429 rate_limited and a Retry-After of that limit's delay.
// Every call within it that names a code counts toward that code's
// AUTH_HANDOFF_CODE_RATE_LIMIT; over it, a well-formed request is refused with
// 429 rate_limited and no Retry-After. Both refusals come before the code is
// read, so a refused call leaves the code as it was.
func (h *Handler) Handoff(w http.ResponseWriter, r *http.Request) {
	allowed, retryAfter := h.sessions.AllowHandoff(h.sessions.ClientIP(r))
	var req handoffRequest
	if !server.Decode(w, r, &req) {
		return
	}
	if !allowed {
		apiresp.WriteError(w, r, apiresp.RateLimited(retryAfter))
		return
	}
	codeAllowed := req.Code == "" || h.sessions.AllowHandoffCode(req.Code)
	if details := required([2]string{"code", req.Code}, [2]string{"verifier", req.Verifier}); len(details) > 0 {
		apiresp.WriteError(w, r, apiresp.InvalidInput(details...))
		return
	}
	if !codeAllowed {
		// Only the client-IP limit reports a delay.
		apiresp.WriteError(w, r, apiresp.RateLimited(0))
		return
	}
	resp, err := h.sessions.ExchangeHandoff(r.Context(), req.Code, req.Verifier)
	if err != nil {
		writeError(w, r, err)
		return
	}
	localauth.SetIssuedHostCookie(w, r, resp.HostCookie())
	apiresp.WriteJSON(w, http.StatusOK, resp)
}
