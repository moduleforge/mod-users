package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	localauth "github.com/moduleforge/mod-users/api/internal/auth"
	usersdb "github.com/moduleforge/mod-users/model/db"
)

// hostCookieBytes is the entropy of a host cookie value: 256 bits from the
// CSPRNG, rendered as 43 unpadded base64url characters.
const hostCookieBytes = 32

// hostCookieValueLen is the length of a well-formed host cookie value.
const hostCookieValueLen = 43

// HostCookie is the host cookie value issued to a new host session: the
// opaque value, the host session's expires_at (the cookie never outlives it),
// USERS_COOKIE_PATH and the host's own origin, which the sign-in's request
// checks compare Origin against before the HTTP handler sets the cookie. The raw value exists only here and in the browser;
// the database keeps its SHA-256 digest.
type HostCookie = localauth.IssuedHostCookie

// HostCookieSettings are the deployment facts the host cookie's HTTP side
// needs.
type HostCookieSettings struct {
	// BasePath is USERS_COOKIE_PATH, the public base path of the cookie's
	// two paths ("" derives it from the request).
	BasePath string
	// HostOrigin is the host's own origin (the origin of GUI_BASE_URL: the
	// host serves its GUI and API from one origin), against which the request
	// checks compare Origin when Sec-Fetch-Site is absent. Empty when it
	// cannot be derived, in which case the Origin fallback refuses.
	HostOrigin string
}

// HostCookieSettings returns the host cookie's deployment settings.
func (s *SessionService) HostCookieSettings() HostCookieSettings {
	if s == nil {
		return HostCookieSettings{}
	}
	return HostCookieSettings{BasePath: s.cfg.CookieBasePath, HostOrigin: s.cfg.HostOrigin}
}

// HostCookie returns the host cookie this token response issued, or nil. Only
// a sign-in that created a new host session on a host serving authorize for
// client apps issues one; the HTTP handler sets it on the response.
func (r TokenResponse) HostCookie() *HostCookie { return r.hostCookie }

// hashHostCookie is the SHA-256 digest of a host cookie value, the only form
// the database holds.
func hashHostCookie(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

// wellFormedHostCookie reports whether raw has the shape of an issued value
// (43 base64url characters), so any other value is refused without a lookup.
func wellFormedHostCookie(raw string) bool {
	if len(raw) != hostCookieValueLen {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(raw)
	return err == nil
}

// isHostAudienceSession reports whether sess is a host session: not a
// delegated child, not an impersonation, and carrying the host's own
// audience (no app, or the app whose slug is the host's default audience and
// that registered no client origin). appSlug is the session's app slug.
func (s *SessionService) isHostAudienceSession(ctx context.Context, q usersdb.Querier, sess usersdb.Session, appSlug string) (bool, error) {
	if sess.ParentSessionID.Valid || sess.ImpersonatorSessionID.Valid {
		return false, nil
	}
	if !sess.AppID.Valid {
		return true, nil
	}
	if appSlug != s.cfg.DefaultAudience {
		return false, nil
	}
	origins, err := q.ListAppClientOrigins(ctx, sess.AppID.Int64)
	if err != nil {
		return false, fmt.Errorf("sessions: list session app origins: %w", err)
	}
	return len(origins) == 0, nil
}

// issueHostCookieInTx issues the host cookie of a new host session in the
// caller's transaction and returns it, or nil when the session gets none. A
// session gets one only on an authorization host (never on a client app) that
// serves authorize for client apps (some unarchived client app registered an
// origin; a singleton, or a host whose client apps are all archived, serves
// authorize to no client app), and only when it is a host
// session. The value carries 256 bits from the CSPRNG; the database stores
// its SHA-256 digest, one per host session.
func (s *SessionService) issueHostCookieInTx(ctx context.Context, q usersdb.Querier, sc sessionContext) (*HostCookie, error) {
	if !s.cfg.IssueHostCookies {
		return nil, nil
	}
	host, err := s.isHostAudienceSession(ctx, q, sc.sess, sc.appSlug)
	if err != nil || !host {
		return nil, err
	}
	serves, err := q.AnyAppClientOriginRegistered(ctx)
	if err != nil {
		return nil, fmt.Errorf("sessions: read client origin registry: %w", err)
	}
	if !serves {
		return nil, nil
	}
	b := make([]byte, hostCookieBytes)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("sessions: generate host cookie: %w", err)
	}
	raw := base64.RawURLEncoding.EncodeToString(b)
	if _, err := q.CreateHostSessionCookie(ctx, usersdb.CreateHostSessionCookieParams{
		SessionID: sc.sess.ID, CookieHash: hashHostCookie(raw),
	}); err != nil {
		return nil, fmt.Errorf("sessions: store host cookie: %w", err)
	}
	return &HostCookie{
		Value: raw, ExpiresAt: sc.sess.ExpiresAt.Time, BasePath: s.cfg.CookieBasePath, HostOrigin: s.cfg.HostOrigin,
	}, nil
}

// issueHostCookieOnceInTx issues the host cookie of a host session that has
// none yet (an OIDC sign-in's session, created at the callback and handed to
// the tab through the handoff exchange). A session that already holds one
// gets no second value.
func (s *SessionService) issueHostCookieOnceInTx(ctx context.Context, q usersdb.Querier, sc sessionContext) (*HostCookie, error) {
	if !s.cfg.IssueHostCookies || sc.sess.ParentSessionID.Valid || sc.sess.ImpersonatorSessionID.Valid {
		return nil, nil
	}
	_, err := q.GetHostSessionCookieBySession(ctx, sc.sess.ID)
	switch {
	case err == nil:
		return nil, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("sessions: read host cookie: %w", err)
	}
	return s.issueHostCookieInTx(ctx, q, sc)
}

// HostCookieSession is the host session a host cookie resolves to.
type HostCookieSession struct {
	SessionID   int64
	SessionUUID uuid.UUID
	PrincipalID int64
}

// ResolveHostCookie resolves a host cookie value to its live host session: the
// digest must name a stored reference whose session is unrevoked and
// unexpired. Anything else (a malformed value, an unknown digest, a revoked
// or expired session) is ErrHostCookieUnresolved. The session's other rules
// (host audience, the client app's checks) are the caller's, exactly as for a
// bearer-authenticated call.
func (s *SessionService) ResolveHostCookie(ctx context.Context, raw string) (HostCookieSession, error) {
	if !wellFormedHostCookie(raw) {
		return HostCookieSession{}, ErrHostCookieUnresolved
	}
	sess, err := s.q.GetLiveSessionByHostCookieHash(ctx, hashHostCookie(raw))
	if errors.Is(err, pgx.ErrNoRows) {
		return HostCookieSession{}, ErrHostCookieUnresolved
	}
	if err != nil {
		return HostCookieSession{}, fmt.Errorf("sessions: resolve host cookie: %w", err)
	}
	if live, err := s.sessionLive(ctx, s.q, sess); err != nil {
		return HostCookieSession{}, err
	} else if !live || sess.ParentSessionID.Valid || sess.ImpersonatorSessionID.Valid {
		return HostCookieSession{}, ErrHostCookieUnresolved
	}
	return HostCookieSession{SessionID: sess.ID, SessionUUID: sess.Uuid, PrincipalID: sess.PrincipalID}, nil
}

// ErrHostCookieUnresolved is the refusal of a host cookie that resolves no
// live host session. The HTTP layer answers it 401 unauthenticated.
var ErrHostCookieUnresolved = errors.New("sessions: the host cookie resolves no live host session")

// LogoutHostCookieSession ends the host session a host cookie resolved (POST
// /v1/session/logout carrying only the host cookie), exactly as Logout does
// for a bearer. The revocation is observed as the session's own principal
// acting through its personal profile, else its oldest non-ended profile
// (withFallbackActor).
func (s *SessionService) LogoutHostCookieSession(ctx context.Context, hs HostCookieSession) error {
	actCtx, err := withFallbackActor(ctx, s.pool, hs.PrincipalID, hs.SessionID)
	if err != nil {
		return err
	}
	return s.Logout(actCtx, hs.SessionID)
}

// AuthorizeConfirmation is the answer of a cookie-authenticated authorize call
// without confirm: the account and the client app the user is asked to
// confirm. No code is issued.
type AuthorizeConfirmation struct {
	ConfirmationRequired bool                `json:"confirmation_required"`
	Account              ConfirmationAccount `json:"account"`
	ClientApp            ConfirmationApp     `json:"client_app"`
}

// ConfirmationAccount names the account a cookie-path authorize would sign in
// to the client app.
type ConfirmationAccount struct {
	// Email is the principal's primary email, null when it has none.
	Email *string `json:"email"`
	// Profile is the profile the delegated session would act as, null when no
	// profile is available to act as.
	Profile *ProfileView `json:"profile"`
}

// ConfirmationApp names the client app of a cookie-path authorize.
type ConfirmationApp struct {
	ClientID string `json:"client_id"`
	Name     string `json:"name"`
}

// errPreviewRollback rolls back an authorize preview's transaction.
var errPreviewRollback = errors.New("sessions: authorize preview")

// AuthorizePreview runs every check of Authorize (DelegateInTx) for in, in a
// transaction it then rolls back, and answers the account and client app the
// call would delegate to. It issues no code and leaves no row: the host cookie
// path answers it until the user confirms. Errors are Authorize's.
func (s *SessionService) AuthorizePreview(ctx context.Context, in DelegateInput) (AuthorizeConfirmation, error) {
	var out AuthorizeConfirmation
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		d, err := s.DelegateInTx(ctx, tx, in)
		if err != nil {
			return err
		}
		out = AuthorizeConfirmation{
			ConfirmationRequired: true,
			Account:              ConfirmationAccount{Profile: d.Profile},
			ClientApp:            ConfirmationApp{ClientID: d.ClientAppSlug, Name: d.ClientAppName},
		}
		ident, err := s.usersQ(tx).GetPrimaryEmailByUser(ctx, d.PrincipalID)
		switch {
		case err == nil:
			email := ident.ValueCanon
			out.Account.Email = &email
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("sessions: load primary email: %w", err)
		}
		return errPreviewRollback
	})
	if err != nil && !errors.Is(err, errPreviewRollback) {
		return AuthorizeConfirmation{}, err
	}
	return out, nil
}

// originOf returns the lowercase scheme://host[:port] origin of an absolute
// URL, or "" when raw is not one.
func originOf(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}
