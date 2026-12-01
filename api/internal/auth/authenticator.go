package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/moduleforge/core-api/apiresp"
	coreAuthz "github.com/moduleforge/core-api/authz"
	"github.com/moduleforge/core-api/opctx"
	"github.com/moduleforge/mod-users/api/internal/config"
	"github.com/moduleforge/mod-users/api/internal/useraction"
)

// Sentinel errors from Authenticator.Authenticate. Callers use errors.Is.
var (
	// ErrNoAuthHeader is returned when the request has no Authorization
	// header or the header isn't in "Bearer <token>" form.
	ErrNoAuthHeader = errors.New("auth: no bearer token")
	// ErrInvalidToken is returned when the token fails verification
	// (signature, algorithm, issuer, expiry, audience, or claim shape).
	ErrInvalidToken = errors.New("auth: invalid or expired token")
	// ErrNotLive is returned (wrapped in a *NotLiveError) when the token is
	// valid but its session or credential, or the profile it acts as, is no
	// longer usable.
	ErrNotLive = errors.New("auth: session or profile not live")
)

// Error codes the authentication middleware answers a not-live token with
// (HTTP 401).
const (
	CodeSessionRevoked     = "users.session_revoked"
	CodeProfileUnavailable = "users.profile_unavailable"
)

// livenessStatusOK is the liveness functions' success status.
const livenessStatusOK = "ok"

// revokedStatuses are the liveness statuses that mean the session or
// credential itself is gone (or the token does not belong to it), as opposed
// to a profile-availability lock reason.
var revokedStatuses = map[string]struct{}{
	"session_revoked":      {},
	"session_expired":      {},
	"parent_session_ended": {},
	"principal_mismatch":   {},
	"credential_revoked":   {},
	"credential_expired":   {},
}

// NotLiveError reports a liveness failure. errors.Is(err, ErrNotLive) holds.
type NotLiveError struct {
	// Status is the liveness function's status: a revocation status
	// (session_revoked, session_expired, parent_session_ended,
	// principal_mismatch, credential_revoked, credential_expired) or a
	// profile-availability lock reason (not_held, inactive,
	// principal_disabled, confined, credential_not_authorized,
	// provider_required, acr_too_low).
	Status string
}

func (e *NotLiveError) Error() string { return "auth: not live: " + e.Status }

// Is makes errors.Is(err, ErrNotLive) true.
func (e *NotLiveError) Is(target error) bool { return target == ErrNotLive }

// Code returns the 401 error code: CodeSessionRevoked for a revocation
// status, CodeProfileUnavailable for a lock reason.
func (e *NotLiveError) Code() string {
	if _, revoked := revokedStatuses[e.Status]; revoked {
		return CodeSessionRevoked
	}
	return CodeProfileUnavailable
}

// LockReason returns the profile-availability lock reason, or "" when the
// failure is a revocation.
func (e *NotLiveError) LockReason() string {
	if e.Code() == CodeProfileUnavailable {
		return e.Status
	}
	return ""
}

// livenessResult is one row of the per-request liveness query.
type livenessResult struct {
	Status                  string
	SessionID               int64
	CredentialID            int64
	PrincipalID             int64
	ProfileID               int64
	PartyID                 int64
	ImpersonatorPrincipalID int64
	AppID                   int64
	ACR                     int16
	AMR                     []string
	AuthTime                time.Time
	IsUser                  bool
	IsGuest                 bool
	EmailVerified           bool
	// Audience holds the facts about the audience values the query was
	// asked to check (all false when none were).
	Audience audienceFacts
	// InviteOnly is true when the session's app is invite-only; the
	// authenticator then checks the `login` gate for the acting profile.
	InviteOnly bool
	// GateAppIDs are the invite-only apps among a client-credentials token's
	// audience values; the authenticator checks the `login` gate for the
	// acting profile on each.
	GateAppIDs []int64
}

// livenessFn runs the liveness query for a verified carrier. audSlugs, when
// non-empty, are audience values whose registry facts (registered app,
// client app) the same round trip reads.
type livenessFn func(ctx context.Context, c *carrier, audSlugs []string) (livenessResult, error)

// Authenticator authenticates bearer access tokens: it verifies the EdDSA
// carrier offline, then checks the session (sid) or credential (cid) and the
// acting profile in one database round trip (decision U5), so a revocation
// or a profile lock takes effect on the next request. It is safe for
// concurrent use.
type Authenticator struct {
	verifier *Verifier
	audience audiencePolicy
	liveness livenessFn
	now      func() time.Time

	// appGate authorizes `login` on the session's app for invite-only apps
	// (decision U15). nil refuses every invite-only app.
	appGate coreAuthz.Authorizer
}

// NewAuthenticator builds an Authenticator over pool (liveness), verifier
// (normally NewLocalVerifier's) and the auth configuration (audiences).
func NewAuthenticator(pool *pgxpool.Pool, verifier *Verifier, cfg config.AuthConfig) *Authenticator {
	return &Authenticator{
		verifier: verifier,
		audience: newAudiencePolicy(cfg),
		liveness: poolLiveness(pool),
		now:      time.Now,
	}
}

// NewAuthenticatorWithAppGate is NewAuthenticator plus the authorizer that
// evaluates the invite-only app gate (see SetAppGate). The module manifest
// constructs the authenticator through it.
func NewAuthenticatorWithAppGate(pool *pgxpool.Pool, verifier *Verifier, cfg config.AuthConfig, az coreAuthz.Authorizer) *Authenticator {
	a := NewAuthenticator(pool, verifier, cfg)
	a.SetAppGate(az)
	return a
}

// bearerToken extracts the token of an "Authorization: Bearer <token>"
// header, or returns ErrNoAuthHeader. The authenticator reads no cookie: only
// authorize and logout read the host cookie, through their own gate.
func bearerToken(r *http.Request) (string, error) {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return "", ErrNoAuthHeader
	}
	tok := strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	if tok == "" {
		return "", ErrNoAuthHeader
	}
	return tok, nil
}

// Authenticate resolves the request's bearer token to a live Identity. It
// does not touch the response writer. A token carrying a registered client
// app's audience is refused (ErrInvalidToken); AuthenticateSessionRoute is
// the variant for the session routes, which accept it.
//
// Errors:
//   - ErrNoAuthHeader: missing or non-Bearer Authorization header.
//   - ErrInvalidToken: the token failed verification or its audience is not
//     accepted.
//   - *NotLiveError (errors.Is ErrNotLive): the session or credential is
//     revoked, expired or not the token's, or the profile is unavailable.
//   - any other error: a database fault (treat as 500).
func (a *Authenticator) Authenticate(r *http.Request) (*Identity, error) {
	return a.authenticate(r, false)
}

// AuthenticateSessionRoute is Authenticate for the session routes
// (/v1/session): on an authorization host it also accepts a token carrying a
// registered client app's audience, which acts only on its own session, and
// marks the Identity ClientAudience.
func (a *Authenticator) AuthenticateSessionRoute(r *http.Request) (*Identity, error) {
	return a.authenticate(r, true)
}

func (a *Authenticator) authenticate(r *http.Request, sessionRoute bool) (*Identity, error) {
	raw, err := bearerToken(r)
	if err != nil {
		return nil, err
	}

	c, err := a.verifier.verifyCarrier(raw, a.now())
	if err != nil {
		return nil, ErrInvalidToken
	}
	reject, audSlugs := a.audience.lookup(c.Audience, sessionRoute)
	if reject {
		return nil, ErrInvalidToken
	}

	res, err := a.liveness(r.Context(), c, audSlugs)
	if err != nil {
		return nil, fmt.Errorf("auth: liveness: %w", err)
	}
	aud := a.audience.decide(c.Audience, res.Audience, sessionRoute)
	if !aud.Accepted {
		return nil, ErrInvalidToken
	}
	if res.Status != livenessStatusOK {
		return nil, &NotLiveError{Status: res.Status}
	}

	id := &Identity{
		PrincipalID:             res.PrincipalID,
		PrincipalUUID:           c.PrincipalUUID,
		PrincipalKind:           PrincipalKindServiceAccount,
		ProfileID:               res.ProfileID,
		ProfileUUID:             c.ProfileUUID,
		PartyID:                 res.PartyID,
		SessionID:               res.SessionID,
		SessionUUID:             c.SessionUUID,
		CredentialID:            res.CredentialID,
		AppID:                   res.AppID,
		ACR:                     res.ACR,
		AMR:                     res.AMR,
		AuthTime:                res.AuthTime,
		ImpersonatorPrincipalID: res.ImpersonatorPrincipalID,
		IsGuest:                 res.IsGuest,
		EmailVerified:           res.EmailVerified,
		ClientAudience:          aud.Client,
	}
	if res.IsUser {
		id.PrincipalKind = PrincipalKindUser
	}
	if c.CredentialUUID != uuid.Nil {
		// Client credentials: the credential row has no amr or auth_time;
		// both come from the token (amr ["swk"], auth_time = issue time).
		id.AMR = c.AMR
		id.AuthTime = c.AuthTime
		// The per-request gate of a client-credentials token is the login
		// gate of each invite-only app among its audience values.
		for _, appID := range res.GateAppIDs {
			if err := a.checkAppGate(r.Context(), id, appID); err != nil {
				return nil, err
			}
		}
		return id, nil
	}
	if res.InviteOnly {
		if err := a.checkAppGate(r.Context(), id, id.AppID); err != nil {
			return nil, err
		}
	}
	return id, nil
}

// audienceFactsSQL reads, in the liveness statement, the facts the host's
// audience policy needs about the audience values in $4 (audienceFacts, in
// field order): a registered, unarchived app slug (an app's archived_at lives
// on its entities row); an app with a registered client origin; an unarchived
// app with a registered client origin. Each is an indexed probe
// (public.apps.slug, app_client_origins (app_id, origin)).
const audienceFactsSQL = `
       EXISTS (SELECT 1 FROM public.apps a
                 JOIN public.entities ae ON ae.id = a.id
                WHERE a.slug = ANY($4::text[])
                  AND ae.archived_at IS NULL),
       EXISTS (SELECT 1 FROM mod_users.app_client_origins o
                 JOIN public.apps a ON a.id = o.app_id
                WHERE a.slug = ANY($4::text[])),
       EXISTS (SELECT 1 FROM mod_users.app_client_origins o
                 JOIN public.apps a ON a.id = o.app_id
                 JOIN public.entities ae ON ae.id = a.id
                WHERE a.slug = ANY($4::text[])
                  AND ae.archived_at IS NULL)`

// noAudienceFactsSQL stands in for audienceFactsSQL when the policy needs no
// facts (a client app, whose pinned audience is decided offline). It reads no
// registry table, so a client app's role needs no access to one.
const noAudienceFactsSQL = `
       false, false, false`

// sessionLivenessColumns runs mod_users.session_liveness and, in the same
// statement, reads the user flags the Identity needs, the audience facts
// (%s) and whether the session's app is invite-only. One round trip per
// request (decision U5).
const sessionLivenessColumns = `
SELECT l.status,
       l.session_id,
       l.principal_id,
       l.profile_id,
       l.party_id,
       l.impersonator_principal_id,
       l.app_id,
       l.acr,
       l.amr,
       l.auth_time,
       u.entity_id IS NOT NULL,
       COALESCE(u.is_guest, false),
       EXISTS (SELECT 1 FROM mod_users.user_identifiers i
                WHERE i.user_id = l.principal_id
                  AND i.kind = 'email'
                  AND i.verified_at IS NOT NULL),%s,
       COALESCE(app.invite_only, false)
FROM mod_users.session_liveness($1::uuid, $2::uuid, $3::uuid) l
LEFT JOIN mod_users.users u ON u.entity_id = l.principal_id
LEFT JOIN public.apps app ON app.id = l.app_id`

// credentialLivenessColumns is sessionLivenessColumns' counterpart for
// client-credentials tokens, over mod_users.credential_liveness. In place of
// the session's app it reads the invite-only apps among the token's audience
// values ($4), looked up by slug through public.apps: the client-credentials
// use-time gate.
const credentialLivenessColumns = `
SELECT l.status,
       l.credential_id,
       l.principal_id,
       l.profile_id,
       l.party_id,
       l.acr,
       u.entity_id IS NOT NULL,
       COALESCE(u.is_guest, false),
       EXISTS (SELECT 1 FROM mod_users.user_identifiers i
                WHERE i.user_id = l.principal_id
                  AND i.kind = 'email'
                  AND i.verified_at IS NOT NULL),%s,
       ARRAY(SELECT a.id FROM public.apps a
              WHERE a.slug = ANY($4::text[])
                AND a.invite_only
              ORDER BY a.id)
FROM mod_users.credential_liveness($1::uuid, $2::uuid, $3::uuid) l
LEFT JOIN mod_users.users u ON u.entity_id = l.principal_id`

// The four liveness statements: session or credential, with or without the
// audience facts. The session statement without facts takes no $4.
var (
	sessionLivenessSQL           = fmt.Sprintf(sessionLivenessColumns, audienceFactsSQL)
	sessionLivenessNoFactsSQL    = fmt.Sprintf(sessionLivenessColumns, noAudienceFactsSQL)
	credentialLivenessSQL        = fmt.Sprintf(credentialLivenessColumns, audienceFactsSQL)
	credentialLivenessNoFactsSQL = fmt.Sprintf(credentialLivenessColumns, noAudienceFactsSQL)
)

// poolLiveness returns the production livenessFn over pool. Every value is
// bound as a parameter, never interpolated.
func poolLiveness(pool *pgxpool.Pool) livenessFn {
	return func(ctx context.Context, c *carrier, audSlugs []string) (livenessResult, error) {
		if pool == nil {
			return livenessResult{}, errors.New("no database pool")
		}
		var (
			res                                       livenessResult
			sessionID, credentialID, principalID      *int64
			profileID, partyID, impersonatorID, appID *int64
			acr                                       *int16
			authTime                                  *time.Time
			f                                         = &res.Audience
		)
		var err error
		if c.SessionUUID != uuid.Nil {
			dest := []any{&res.Status, &sessionID, &principalID, &profileID, &partyID,
				&impersonatorID, &appID, &acr, &res.AMR, &authTime,
				&res.IsUser, &res.IsGuest, &res.EmailVerified,
				&f.Registered, &f.Client, &f.LiveClient, &res.InviteOnly}
			if len(audSlugs) > 0 {
				err = pool.QueryRow(ctx, sessionLivenessSQL,
					c.SessionUUID, c.PrincipalUUID, c.ProfileUUID, audSlugs).Scan(dest...)
			} else {
				err = pool.QueryRow(ctx, sessionLivenessNoFactsSQL,
					c.SessionUUID, c.PrincipalUUID, c.ProfileUUID).Scan(dest...)
			}
		} else {
			dest := []any{&res.Status, &credentialID, &principalID, &profileID, &partyID, &acr,
				&res.IsUser, &res.IsGuest, &res.EmailVerified,
				&f.Registered, &f.Client, &f.LiveClient, &res.GateAppIDs}
			query := credentialLivenessNoFactsSQL
			if len(audSlugs) > 0 {
				query = credentialLivenessSQL
			}
			aud := c.Audience
			if aud == nil {
				aud = []string{}
			}
			err = pool.QueryRow(ctx, query,
				c.CredentialUUID, c.PrincipalUUID, c.ProfileUUID, aud).Scan(dest...)
		}
		if err != nil {
			return livenessResult{}, err
		}
		res.SessionID = deref(sessionID)
		res.CredentialID = deref(credentialID)
		res.PrincipalID = deref(principalID)
		res.ProfileID = deref(profileID)
		res.PartyID = deref(partyID)
		res.ImpersonatorPrincipalID = deref(impersonatorID)
		res.AppID = deref(appID)
		res.ACR = deref(acr)
		if authTime != nil {
			res.AuthTime = *authTime
		}
		return res, nil
	}
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// lockAppLoginNotGranted is the profile-unavailable lock reason of an
// invite-only app that does not admit the acting profile
// (service.LockAppLoginNotGranted).
const lockAppLoginNotGranted = "app_login_not_granted"

// SetAppGate installs the authorizer that evaluates the invite-only app gate:
// whenever the session's app has apps.invite_only, a request is live only if
// Authorize(ctx-with-acting-profile, "login", &app.entity_id) allows it
// (decision U15), so a revoked or removed `login` grant takes effect on the
// next request. A client-credentials token is gated the same way on each
// invite-only app among its audience values. Without a gate, every
// invite-only app is refused. An app that
// is not invite-only costs no extra query. Call it once at startup, before
// the authenticator serves requests.
func (a *Authenticator) SetAppGate(az coreAuthz.Authorizer) {
	a.appGate = az
}

// isStepUpRequired reports whether err is, or wraps, the engine's assurance
// refusal: an action-required error with code users.step_up_required.
func isStepUpRequired(err error) bool {
	var action *apiresp.ActionRequiredError
	return errors.As(err, &action) && action.Action().Code == useraction.StepUpRequired.Code
}

// checkAppGate applies the invite-only app gate of the app appID to the
// authenticated identity: the session's app for a session token, each
// invite-only audience app for a client-credentials token. A refusal is the
// profile-unavailable failure with lock reason app_login_not_granted. An
// engine step-up refusal (the operator set min_acr or max_auth_age on
// `login`) propagates unchanged as the action-required error (409
// users.step_up_required, rendered by writeAuthError), exactly as
// SessionService.gateFor does; any other error (a database fault) is wrapped.
func (a *Authenticator) checkAppGate(ctx context.Context, id *Identity, appID int64) error {
	denied := &NotLiveError{Status: lockAppLoginNotGranted}
	if a.appGate == nil || appID <= 0 {
		return denied
	}
	// WHY no system-actor marker: the candidate is the authenticated caller's
	// own session or credential (and impersonator, if any), not trusted code.
	// IMPLIES: the engine gates the app login check like the request itself:
	// assurance and owning-party policy apply.
	candidate := opctx.WithAuthContext(ctx, opctx.AuthContext{
		PrincipalID:             id.PrincipalID,
		ProfileID:               id.ProfileID,
		SessionID:               id.SessionID,
		CredentialID:            id.CredentialID,
		ImpersonatorPrincipalID: id.ImpersonatorPrincipalID,
		ACR:                     id.ACR,
		AuthTime:                id.AuthTime,
	})
	err := a.appGate.Authorize(candidate, "login", &appID)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, apiresp.ErrForbidden), errors.Is(err, apiresp.ErrUnauthenticated):
		return denied
	case isStepUpRequired(err):
		return err
	default:
		return fmt.Errorf("auth: app gate: %w", err)
	}
}
