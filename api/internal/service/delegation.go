package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/moduleforge/core-api/apiresp"
	localauth "github.com/moduleforge/mod-users/api/internal/auth"
	usersdb "github.com/moduleforge/mod-users/model/db"
)

// Detail codes of the authorize refusals (the contract's authorize errors:
// top-level `forbidden`, a namespaced users.* detail code).
const (
	CodeClientNotRegistered  = "users.client_not_registered"
	CodeDelegationNotAllowed = "users.delegation_not_allowed"
)

var (
	// ErrClientNotRegistered refuses a delegation to an unknown or archived
	// client app, to an app with no registered origin, to a redirect origin the
	// app has not registered, and to the host's own app. The causes answer
	// identically, so authorize does not reveal which apps exist. 403
	// `forbidden` with detail users.client_not_registered.
	ErrClientNotRegistered = &AuthError{
		Status: http.StatusForbidden, Code: "forbidden", Message: "the client app is not registered",
		Details: []apiresp.FieldError{{Field: "client_id", Code: CodeClientNotRegistered, Message: "the client app is not registered"}},
	}

	// ErrDelegationNotAllowed refuses a delegation whose source session is not
	// a host session: a delegated child, an impersonation, or a session whose
	// audience is a client app rather than the host's own. 403 `forbidden`
	// with detail users.delegation_not_allowed.
	ErrDelegationNotAllowed = &AuthError{
		Status: http.StatusForbidden, Code: "forbidden", Message: "this session cannot authorize an app",
		Details: []apiresp.FieldError{{Field: "session", Code: CodeDelegationNotAllowed, Message: "only a host session can authorize an app"}},
	}
)

// ClientCallbackPath is the client app's GUI route that redeems an authorize
// code (users-gui's USERS_GUI_ROUTES.authCallback).
const ClientCallbackPath = "/auth/callback"

// DelegateInput is the input of DelegateInTx and Authorize.
type DelegateInput struct {
	// ParentSessionID is the host session delegating (the caller's session).
	ParentSessionID int64
	// ClientAppSlug is the client app's slug (authorize's client_id).
	ClientAppSlug string
	// CodeChallenge is the client tab's PKCE challenge (S256: the unpadded
	// base64url SHA-256 of its verifier, 43 characters).
	CodeChallenge string
	// RedirectOrigin optionally names which registered origin of the client
	// app receives the code. It must equal a registered origin exactly. It is
	// required when the app registered more than one origin.
	RedirectOrigin string
	// ActingProfileUUID is the profile the caller's access token acts as.
	// When the client app admits it, the child is gated and observed as that
	// profile; otherwise the landing chain picks the profile, as at sign-in.
	ActingProfileUUID uuid.UUID
}

// Delegation is the outcome of DelegateInTx.
type Delegation struct {
	// Code is the raw login_handoff code: 60 seconds, single use, redeemable
	// at POST /v1/auth/handoff only with the verifier of CodeChallenge. It is
	// returned only now; the database keeps its hash.
	Code string
	// RedirectOrigin is the registered origin of the client app the code is
	// delivered to.
	RedirectOrigin string
	// ChildSessionUUID is the delegated child session the code carries.
	ChildSessionUUID uuid.UUID
	// Created is true when this call created the child, false when it reused
	// the live child of the (parent, app) pair.
	Created bool
	// PrincipalID is the delegating principal.
	PrincipalID int64
	// Profile is the profile the child is gated and observed as, and the
	// profile the redeemed token acts as; nil when no profile is available to
	// act as.
	Profile *ProfileView
	// ClientAppSlug and ClientAppName name the client app.
	ClientAppSlug string
	ClientAppName string
}

// AllowAuthorize counts one POST /v1/session/authorize call of the host
// session and reports whether the session is within AUTH_AUTHORIZE_RATE_LIMIT
// calls in the current one-minute window, with the time until the session's
// window resets (between one second and the window). Every call counts,
// refused ones included.
func (s *SessionService) AllowAuthorize(sessionID int64) (bool, time.Duration) {
	if s == nil || s.authorizeLimit == nil {
		return false, rateLimitWindow
	}
	return s.authorizeLimit.allow(sessionID)
}

// Authorize runs DelegateInTx in its own transaction (POST
// /v1/session/authorize).
func (s *SessionService) Authorize(ctx context.Context, in DelegateInput) (Delegation, error) {
	var out Delegation
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = s.DelegateInTx(ctx, tx, in)
		return err
	})
	if err != nil {
		return Delegation{}, err
	}
	return out, nil
}

// lockSessionSQL takes the row lock DelegateInTx holds on the parent session,
// so a concurrent revocation of the parent and concurrent delegations from it
// serialize with the delegation.
const lockSessionSQL = `SELECT id FROM mod_users.sessions WHERE id = $1 FOR UPDATE`

// DelegateInTx delegates the host session in.ParentSessionID to the client app
// in.ClientAppSlug and returns a login_handoff code for the delegated child
// session, in the caller's transaction (it does not commit). It authorizes
// nothing beyond the rules below: the caller has authenticated the parent's
// own token.
//
//   - The parent is loaded under a row lock. A revoked or expired parent is
//     ErrSessionRevoked. A parent that is itself delegated, an impersonation,
//     or whose audience is not the host's own (its app_id is NULL, or the app
//     whose slug is the host's default audience and that registered no client
//     origin) is ErrDelegationNotAllowed.
//   - The client app must exist, be unarchived, differ from the host's own
//     app, and have a registered origin; the redirect origin is
//     in.RedirectOrigin when set (it must be registered), else the app's only
//     registered origin. Otherwise ErrClientNotRegistered; an app with several
//     origins and no in.RedirectOrigin is an invalid-input error on
//     redirect_origin.
//   - The live child of (parent, app) is reused as it is, or a child is
//     created: the parent's principal, acr, amr, auth_time and expires_at,
//     with the parent's factors copied (credential ids, asserted_acr,
//     verified_at). A concurrent creation of the same child is resolved by
//     reading the winner.
//   - The app's invite-only login gate runs as at sign-in: the acting profile
//     is in.ActingProfileUUID when the app admits it, else the landing chain's
//     choice, else the first available profile; with none available the
//     delegation names no profile and writes no observation. A refusal (ErrAppLoginNotGranted, the step-up action,
//     ProfileUnavailable) leaves no child row behind.
//   - A newly created child writes the `login` `session` observation, its
//     metadata naming the parent session's uuid. A reused child writes none.
//   - The code is a login_handoff challenge on the child, bound to
//     in.CodeChallenge and to the delegation's profile, living 60 seconds.
//     Redeeming it acts as that profile or is refused (ExchangeHandoff).
func (s *SessionService) DelegateInTx(ctx context.Context, tx pgx.Tx, in DelegateInput) (Delegation, error) {
	if !localauth.ValidHandoffChallenge(in.CodeChallenge) {
		return Delegation{}, invalidField("code_challenge", "users.code_challenge_invalid",
			"code_challenge must be the unpadded base64url SHA-256 of a verifier")
	}
	q := s.usersQ(tx)

	parent, err := s.lockDelegationParent(ctx, tx, q, in.ParentSessionID)
	if err != nil {
		return Delegation{}, err
	}
	parentSC, err := s.loadSessionContext(ctx, tx, parent)
	if err != nil {
		return Delegation{}, err
	}
	if host, err := s.isHostAudienceSession(ctx, q, parent, parentSC.appSlug); err != nil {
		return Delegation{}, err
	} else if !host {
		return Delegation{}, ErrDelegationNotAllowed
	}

	app, origin, err := s.resolveClient(ctx, tx, q, parent, in)
	if err != nil {
		return Delegation{}, err
	}

	// Everything that may create the child runs in a savepoint, so a refusal
	// rolls a newly created child back.
	sp, err := tx.Begin(ctx)
	if err != nil {
		return Delegation{}, fmt.Errorf("sessions: begin delegation savepoint: %w", err)
	}
	defer func() { _ = sp.Rollback(ctx) }()
	child, created, err := s.findOrCreateChild(ctx, sp, parent, app.ID)
	if err != nil {
		return Delegation{}, err
	}
	profile, err := s.gateDelegation(ctx, sp, child, created, parent, in.ActingProfileUUID)
	if err != nil {
		return Delegation{}, err
	}
	if err := sp.Commit(ctx); err != nil {
		return Delegation{}, fmt.Errorf("sessions: release delegation savepoint: %w", err)
	}

	handoff := IssueTokenInput{
		Kind:        ChallengeLoginHandoff,
		Subject:     Subject{PrincipalID: child.PrincipalID, SessionID: child.ID},
		BindingHash: in.CodeChallenge,
	}
	if profile != nil {
		handoff.ProfileID = profile.id
	}
	issued, err := s.challenges.IssueTokenInTx(ctx, tx, handoff)
	if err != nil {
		return Delegation{}, err
	}
	return Delegation{
		Code: issued.Code, RedirectOrigin: origin, ChildSessionUUID: child.Uuid, Created: created,
		PrincipalID: child.PrincipalID, Profile: profile, ClientAppSlug: app.Slug, ClientAppName: app.Name,
	}, nil
}

// lockDelegationParent locks and loads the delegating session and checks it
// is a live host session.
func (s *SessionService) lockDelegationParent(ctx context.Context, tx pgx.Tx, q usersdb.Querier, sessionID int64) (usersdb.Session, error) {
	if sessionID <= 0 {
		return usersdb.Session{}, ErrSessionRevoked
	}
	if _, err := tx.Exec(ctx, lockSessionSQL, sessionID); err != nil {
		return usersdb.Session{}, fmt.Errorf("sessions: lock parent session: %w", err)
	}
	parent, err := q.GetSessionByID(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return usersdb.Session{}, ErrSessionRevoked
	}
	if err != nil {
		return usersdb.Session{}, fmt.Errorf("sessions: load parent session: %w", err)
	}
	if live, err := s.sessionLive(ctx, q, parent); err != nil {
		return usersdb.Session{}, err
	} else if !live {
		return usersdb.Session{}, ErrSessionRevoked
	}
	if parent.ParentSessionID.Valid || parent.ImpersonatorSessionID.Valid {
		return usersdb.Session{}, ErrDelegationNotAllowed
	}
	return parent, nil
}

// delegationClient is the client app a delegation targets.
type delegationClient struct {
	ID   int64
	Slug string
	Name string
}

// resolveClient resolves the client app and the registered origin the code is
// delivered to.
func (s *SessionService) resolveClient(ctx context.Context, tx pgx.Tx, q usersdb.Querier, parent usersdb.Session, in DelegateInput) (delegationClient, string, error) {
	slug := strings.TrimSpace(in.ClientAppSlug)
	if slug == "" || slug == s.cfg.DefaultAudience {
		return delegationClient{}, "", ErrClientNotRegistered
	}
	app, err := s.coreQuerier(tx).GetAppBySlug(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return delegationClient{}, "", ErrClientNotRegistered
	}
	if err != nil {
		return delegationClient{}, "", fmt.Errorf("sessions: resolve client app: %w", err)
	}
	if app.ArchivedAt != nil || (parent.AppID.Valid && parent.AppID.Int64 == app.ID) {
		return delegationClient{}, "", ErrClientNotRegistered
	}
	rows, err := q.ListAppClientOrigins(ctx, app.ID)
	if err != nil {
		return delegationClient{}, "", fmt.Errorf("sessions: list client origins: %w", err)
	}
	origin, err := pickRedirectOrigin(rows, in.RedirectOrigin)
	if err != nil {
		return delegationClient{}, "", err
	}
	return delegationClient{ID: app.ID, Slug: app.Slug, Name: app.Name}, origin, nil
}

// pickRedirectOrigin chooses the registered origin a code goes to: requested
// when set (it must be registered, compared exactly), else the only registered
// origin. A caller-supplied origin that is not registered is never used.
func pickRedirectOrigin(rows []usersdb.AppClientOrigin, requested string) (string, error) {
	if len(rows) == 0 {
		return "", ErrClientNotRegistered
	}
	if requested != "" {
		for _, r := range rows {
			if r.Origin == requested {
				return r.Origin, nil
			}
		}
		return "", ErrClientNotRegistered
	}
	if len(rows) > 1 {
		return "", invalidField("redirect_origin", "users.redirect_origin_required",
			"the client app registered several origins; name one in redirect_origin")
	}
	return rows[0].Origin, nil
}

// findOrCreateChild returns the live child of (parent, app), creating it with
// the parent's assurance, lifetime and factors when there is none.
func (s *SessionService) findOrCreateChild(ctx context.Context, tx pgx.Tx, parent usersdb.Session, appID int64) (usersdb.Session, bool, error) {
	q := s.usersQ(tx)
	key := usersdb.GetLiveChildSessionParams{
		ParentSessionID: pgtype.Int8{Int64: parent.ID, Valid: true},
		AppID:           pgtype.Int8{Int64: appID, Valid: true},
	}
	child, err := q.GetLiveChildSession(ctx, key)
	if err == nil {
		return child, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return usersdb.Session{}, false, fmt.Errorf("sessions: find delegated session: %w", err)
	}

	// The insert runs in its own savepoint: losing the race for the (parent,
	// app) slot aborts only it, and the winner is read back.
	insert, err := tx.Begin(ctx)
	if err != nil {
		return usersdb.Session{}, false, fmt.Errorf("sessions: begin child insert: %w", err)
	}
	defer func() { _ = insert.Rollback(ctx) }()
	child, err = s.usersQ(insert).CreateDelegatedSession(ctx, usersdb.CreateDelegatedSessionParams{
		PrincipalID:     parent.PrincipalID,
		AppID:           pgtype.Int8{Int64: appID, Valid: true},
		Acr:             parent.Acr,
		Amr:             parent.Amr,
		AuthTime:        parent.AuthTime,
		ExpiresAt:       parent.ExpiresAt,
		ParentSessionID: pgtype.Int8{Int64: parent.ID, Valid: true},
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == uniqueViolationSQLState {
			if rbErr := insert.Rollback(ctx); rbErr != nil {
				return usersdb.Session{}, false, fmt.Errorf("sessions: roll back child insert: %w", rbErr)
			}
			winner, err := q.GetLiveChildSession(ctx, key)
			if err != nil {
				return usersdb.Session{}, false, fmt.Errorf("sessions: read concurrent delegated session: %w", err)
			}
			return winner, false, nil
		}
		if IsSessionInvariantError(err) {
			return usersdb.Session{}, false, ErrDelegationNotAllowed
		}
		return usersdb.Session{}, false, fmt.Errorf("sessions: create delegated session: %w", err)
	}
	factors, err := s.usersQ(insert).CopySessionFactors(ctx, usersdb.CopySessionFactorsParams{
		ChildSessionID: child.ID, ParentSessionID: parent.ID,
	})
	if err != nil {
		return usersdb.Session{}, false, fmt.Errorf("sessions: copy factors: %w", err)
	}
	if len(factors) == 0 {
		return usersdb.Session{}, false, errors.New("sessions: the parent session has no factor to copy")
	}
	if err := insert.Commit(ctx); err != nil {
		return usersdb.Session{}, false, fmt.Errorf("sessions: release child insert: %w", err)
	}
	return child, true, nil
}

// gateDelegation runs the client app's login gate for the child as sign-in
// does, observes a newly created child as its acting profile, and returns that
// profile.
func (s *SessionService) gateDelegation(ctx context.Context, tx pgx.Tx, child usersdb.Session, created bool, parent usersdb.Session, acting uuid.UUID) (*ProfileView, error) {
	q := s.usersQ(tx)
	sc, err := s.loadSessionContext(ctx, tx, child)
	if err != nil {
		return nil, err
	}
	user, err := q.GetUserByEntityID(ctx, child.PrincipalID)
	if err != nil {
		return nil, fmt.Errorf("sessions: load user: %w", err)
	}
	credDefault, err := factorDefaultProfile(ctx, q, child.ID)
	if err != nil {
		return nil, err
	}
	landed, views, err := s.land(ctx, tx, sc, landingInput{
		credentialDefaultProfileID: credDefault,
		userDefaultProfileID:       user.DefaultProfileID.Int64,
	})
	if err != nil {
		return nil, err
	}
	if acting != uuid.Nil {
		if v, ok := findView(views, acting); ok && v.Available {
			landed = &v
		}
	}
	if len(views) == 0 {
		return nil, ProfileUnavailable("not_held")
	}
	if landed == nil && sc.inviteOnly && !anyAvailable(views) && anyGateLocked(views) {
		return nil, ErrAppLoginNotGranted
	}
	actor := delegationActor(landed, views)
	if actor == nil || !created {
		return actor, nil
	}
	return actor, s.observeLogin(ctx, tx, child, actor.id, map[string]any{"parent_session_uuid": parent.Uuid.String()})
}

// delegationActor is the profile a delegated child acts as: the landed
// profile, else the first available view, else nil.
func delegationActor(landed *ProfileView, views []ProfileView) *ProfileView {
	if landed != nil {
		return landed
	}
	for i := range views {
		if views[i].Available {
			v := views[i]
			return &v
		}
	}
	return nil
}
