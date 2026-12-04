package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/moduleforge/core-api/apiresp"
	"github.com/moduleforge/core-api/opctx"
	localauth "github.com/moduleforge/mod-users/api/internal/auth"
	usersdb "github.com/moduleforge/mod-users/model/db"
)

// dummyPasswordHash is a valid argon2id PHC string verified when no password
// credential matches, so a miss costs the same time as a wrong password.
const dummyPasswordHash = "$argon2id$v=19$m=65536,t=3,p=2$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

// dummySecretHash is compared when no API key matches a client id, so a miss
// costs the same as a wrong secret.
var dummySecretHash = HashToken("dummy-client-secret")

// ResolveSignInApp maps the app slug of a direct sign-in (password, email
// code, guest, registration) to its id. "" is no app (0). An unknown or
// archived app is an invalid-input error on field "app"; a registered client
// app (one with a registered client origin) is ErrDirectSignInNotAllowed,
// because its sessions are delegated children of a host session, created only
// by authorize and the handoff.
func (s *SessionService) ResolveSignInApp(ctx context.Context, slug string) (int64, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return 0, nil
	}
	app, err := s.coreQ.GetAppBySlug(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && app.ArchivedAt != nil) {
		return 0, invalidField("app", "users.app_unknown", "unknown app")
	}
	if err != nil {
		return 0, fmt.Errorf("sessions: resolve app: %w", err)
	}
	if err := refuseClientApp(ctx, s.q, app.ID); err != nil {
		return 0, err
	}
	return app.ID, nil
}

// refuseClientApp returns ErrDirectSignInNotAllowed when appID has a
// registered client origin (the test isHostAudienceSession and the CORS
// allow-list use).
func refuseClientApp(ctx context.Context, q usersdb.Querier, appID int64) error {
	origins, err := q.ListAppClientOrigins(ctx, appID)
	if err != nil {
		return fmt.Errorf("sessions: list app client origins: %w", err)
	}
	if len(origins) > 0 {
		return ErrDirectSignInNotAllowed
	}
	return nil
}

// ---------------------------------------------------------------------------
// password and email-code sign-in
// ---------------------------------------------------------------------------

// LoginInput is the input of LoginWithPassword and LoginWithEmailCode.
type LoginInput struct {
	Email string
	// Password (LoginWithPassword) or Code (LoginWithEmailCode).
	Password string
	Code     string
	// AppSlug is the optional app to sign in to.
	AppSlug string
	// ProfileUUID optionally names the profile to land on.
	ProfileUUID uuid.UUID
}

// LoginWithPassword signs in with an email identifier and the password bound
// to it, and starts a session (StartSessionInTx). Every credential failure
// is ErrInvalidCredentials and costs one password verification. The app is
// resolved first (ResolveSignInApp), so an unknown app or a registered client
// app is refused before any password is verified. The credential's
// last_used_at is touched.
func (s *SessionService) LoginWithPassword(ctx context.Context, in LoginInput) (TokenResponse, error) {
	appID, err := s.ResolveSignInApp(ctx, in.AppSlug)
	if err != nil {
		return TokenResponse{}, err
	}
	canon := CanonicalizeEmail(in.Email)
	row, err := s.q.GetActivePasswordLogin(ctx, usersdb.GetActivePasswordLoginParams{
		Kind: IdentifierKindEmail, ValueCanon: canon,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		_, _ = localauth.VerifyPassword(in.Password, dummyPasswordHash)
		return TokenResponse{}, ErrInvalidCredentials
	}
	if err != nil {
		return TokenResponse{}, fmt.Errorf("sessions: look up password: %w", err)
	}
	ok, err := localauth.VerifyPassword(in.Password, row.Hash)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("sessions: verify password: %w", err)
	}
	if !ok {
		return TokenResponse{}, ErrInvalidCredentials
	}
	return s.signIn(ctx, row.Credential, appID, in)
}

// LoginWithEmailCode signs in with an email identifier and a code previously
// sent by RequestLoginCode, through the identifier's email_otp credential.
// Every failure (unknown email, no email_otp credential, wrong or exhausted
// code) is ErrInvalidCredentials; the code's attempt counter is the
// ChallengeService's. The app is resolved first (ResolveSignInApp), so a
// refused app leaves the code unconsumed and its attempts uncounted.
func (s *SessionService) LoginWithEmailCode(ctx context.Context, in LoginInput) (TokenResponse, error) {
	appID, err := s.ResolveSignInApp(ctx, in.AppSlug)
	if err != nil {
		return TokenResponse{}, err
	}
	identifier, otp, err := s.emailOTPFor(ctx, CanonicalizeEmail(in.Email))
	if err != nil {
		return TokenResponse{}, err
	}
	if identifier.ID == 0 {
		burnCompare(in.Code)
		return TokenResponse{}, ErrInvalidCredentials
	}
	if _, err := s.challenges.VerifyCode(ctx, VerifyCodeInput{
		Kind:    ChallengeEmailCode,
		Subject: Subject{PrincipalID: identifier.UserID, IdentifierID: identifier.ID},
		Code:    in.Code,
	}); err != nil {
		if errors.Is(err, ErrInvalidCode) {
			return TokenResponse{}, ErrInvalidCredentials
		}
		return TokenResponse{}, err
	}
	return s.signIn(ctx, otp, appID, in)
}

// LoginWithDeviceToken signs a guest back in with the device token its anon
// credential was issued with (POST /v1/auth/anonymous with device_token). The
// token must belong to an active anon credential registered for deviceID;
// anything else is ErrInvalidCredentials. The app is resolved first
// (ResolveSignInApp), before the token is looked up.
func (s *SessionService) LoginWithDeviceToken(ctx context.Context, deviceID, token, appSlug string) (TokenResponse, error) {
	appID, err := s.ResolveSignInApp(ctx, appSlug)
	if err != nil {
		return TokenResponse{}, err
	}
	row, err := s.q.GetActiveAnonByTokenHash(ctx, HashToken(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return TokenResponse{}, ErrInvalidCredentials
	}
	if err != nil {
		return TokenResponse{}, fmt.Errorf("sessions: look up device token: %w", err)
	}
	if row.DeviceID != strings.TrimSpace(deviceID) {
		return TokenResponse{}, ErrInvalidCredentials
	}
	return s.signIn(ctx, row.Credential, appID, LoginInput{})
}

// emailOTPFor returns the email identifier with value canon and its active
// email_otp credential. Both are zero when either is missing.
func (s *SessionService) emailOTPFor(ctx context.Context, canon string) (usersdb.UserIdentifier, usersdb.Credential, error) {
	if canon == "" {
		return usersdb.UserIdentifier{}, usersdb.Credential{}, nil
	}
	identifier, err := s.q.GetIdentifierByKindValue(ctx, usersdb.GetIdentifierByKindValueParams{
		Kind: IdentifierKindEmail, ValueCanon: canon,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return usersdb.UserIdentifier{}, usersdb.Credential{}, nil
	}
	if err != nil {
		return usersdb.UserIdentifier{}, usersdb.Credential{}, fmt.Errorf("sessions: look up identifier: %w", err)
	}
	otp, err := s.q.GetActiveEmailOTPByIdentifier(ctx, identifier.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return usersdb.UserIdentifier{}, usersdb.Credential{}, nil
	}
	if err != nil {
		return usersdb.UserIdentifier{}, usersdb.Credential{}, fmt.Errorf("sessions: look up email_otp: %w", err)
	}
	return identifier, otp.Credential, nil
}

// signIn starts a session for a verified credential in its own transaction,
// signed in to appID (resolved by ResolveSignInApp before the credential was
// checked; 0 for none).
func (s *SessionService) signIn(ctx context.Context, cred usersdb.Credential, appID int64, in LoginInput) (TokenResponse, error) {
	var resp TokenResponse
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		resp, err = s.StartSessionInTx(ctx, tx, StartSessionInput{
			PrincipalID:                cred.PrincipalID,
			AppID:                      appID,
			Factors:                    []Factor{{CredentialID: cred.ID}},
			CredentialDefaultProfileID: cred.DefaultProfileID.Int64,
			RequestedProfileUUID:       in.ProfileUUID,
		})
		if err != nil {
			return err
		}
		if err := s.usersQ(tx).TouchCredentialLastUsed(ctx, cred.ID); err != nil {
			return fmt.Errorf("sessions: touch credential: %w", err)
		}
		return nil
	})
	if err != nil {
		return TokenResponse{}, err
	}
	return resp, nil
}

// RequestLoginCode mints an email_code challenge for the email identifier and
// emails it, when the identifier exists and has an active email_otp
// credential (decision U12: only a verified email has one). An unknown email,
// a missing credential and a request inside the cooldown are silently
// skipped (nil), so callers can answer uniformly; only a fault is an error.
func (s *SessionService) RequestLoginCode(ctx context.Context, email string) error {
	canon := CanonicalizeEmail(email)
	identifier, _, err := s.emailOTPFor(ctx, canon)
	if err != nil || identifier.ID == 0 {
		return err
	}
	var issued IssuedChallenge
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		issued, err = s.challenges.IssueCodeInTx(ctx, tx, IssueCodeInput{
			Kind:    ChallengeEmailCode,
			Subject: Subject{PrincipalID: identifier.UserID, IdentifierID: identifier.ID},
		})
		return err
	})
	if errors.Is(err, ErrChallengeCooldown) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.challenges.DeliverCode(ctx, identifier.ValueCanon, ChallengeEmailCode, issued.Code)
}

// ---------------------------------------------------------------------------
// refresh
// ---------------------------------------------------------------------------

// Refresh rotates a refresh token (grant_type=refresh_token) and issues an
// access token acting as profileUUID, re-running the profile's availability
// (decision U6). The new refresh token stays in the presented token's
// lineage and expires AUTH_SESSION_IDLE_TIMEOUT from now.
//
// Errors: ErrRefreshReuse (after revoking the whole session with reason
// refresh_reuse, committed) when the token was already used, whatever the
// lineage's failure count; ErrSessionRevoked for an unknown or expired token
// or a session that is not live (a delegated child whose parent is revoked or
// expired included); the profile's unavailability (ProfileUnavailable,
// ErrAppLoginNotGranted), in which case the rotation is rolled back and the
// token stays usable; ErrRefreshLineageLimited, before any write, when an
// unspent token's lineage has taken AUTH_REFRESH_FAILURE_LIMIT failed
// refreshes in the current one-minute window.
//
// The lineage limit counts failed attempts only, and only once the presented
// token resolves to a stored refresh token: an unknown token counts toward no
// lineage, and a successful refresh never counts, so a guessed token cannot
// lock the holder out. Whoever holds a token of the lineage, a stale one
// included, can exhaust it for one window by failing refreshes, which refuses
// the lineage's unspent tokens with ErrRefreshLineageLimited; a spent token is
// never limited, because replaying it always triggers reuse revocation. Every
// refusal above except an internal error counts as a failure. The limit
// check and the failure record are not atomic, so concurrent failures can
// overshoot the limit slightly.
func (s *SessionService) Refresh(ctx context.Context, refreshToken string, profileUUID uuid.UUID) (TokenResponse, error) {
	if refreshToken == "" {
		return TokenResponse{}, ErrSessionRevoked
	}
	hash := HashToken(refreshToken)
	var (
		resp  TokenResponse
		reuse bool
		// lineage is the presented token's lineage once it resolves.
		lineage uuid.UUID
	)
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		q := s.usersQ(tx)
		presented, err := q.GetRefreshTokenByHash(ctx, hash)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSessionRevoked
		}
		if err != nil {
			return fmt.Errorf("sessions: look up refresh token: %w", err)
		}
		lineage = presented.LineageUuid
		if presented.UsedAt != nil {
			reuse = true
			return s.revokeForReuse(ctx, tx, q, presented.SessionID)
		}
		if s.refreshLineageExhausted(presented.LineageUuid) {
			return ErrRefreshLineageLimited
		}
		used, err := q.UseRefreshToken(ctx, hash)
		if errors.Is(err, pgx.ErrNoRows) {
			// The presented row was unused when read: either it has
			// expired, or a concurrent refresh used it first.
			if !presented.ExpiresAt.Time.After(s.now()) {
				return ErrSessionRevoked // expired
			}
			reuse = true
			return s.revokeForReuse(ctx, tx, q, presented.SessionID)
		}
		if err != nil {
			return fmt.Errorf("sessions: use refresh token: %w", err)
		}

		sess, err := q.GetSessionByID(ctx, used.SessionID)
		if err != nil {
			return fmt.Errorf("sessions: load session: %w", err)
		}
		if live, err := s.sessionLive(ctx, q, sess); err != nil {
			return err
		} else if !live {
			return ErrSessionRevoked
		}
		sc, err := s.loadSessionContext(ctx, tx, sess)
		if err != nil {
			return err
		}
		views, err := s.sessionViews(ctx, tx, sc)
		if err != nil {
			return err
		}
		profile, ok := findView(views, profileUUID)
		if !ok {
			return ProfileUnavailable("not_held")
		}
		if !profile.Available {
			return unavailableError(profile)
		}

		next, err := s.mintRefreshInTx(ctx, q, sess, used.LineageUuid)
		if err != nil {
			return err
		}
		if err := q.SetRefreshTokenReplacedBy(ctx, usersdb.SetRefreshTokenReplacedByParams{
			ID: used.ID, ReplacedByID: pgtype.Int8{Int64: next.row.ID, Valid: true},
		}); err != nil {
			return fmt.Errorf("sessions: link refresh token: %w", err)
		}
		if err := q.TouchSession(ctx, sess.ID); err != nil {
			return fmt.Errorf("sessions: touch session: %w", err)
		}
		resp, err = s.tokenResponse(sc, &profile, views, &next.token)
		return err
	})
	if reuse && err == nil {
		err = ErrRefreshReuse
	}
	if err != nil {
		if lineage != uuid.Nil && refreshFailure(err) {
			s.recordRefreshFailure(lineage)
		}
		return TokenResponse{}, err
	}
	return resp, nil
}

// refreshFailure reports whether a Refresh error is a refusal of the
// presented token or profile, which counts toward the lineage's failure limit,
// rather than an internal error.
func refreshFailure(err error) bool {
	var ae *AuthError
	return errors.As(err, &ae) || isStepUpRequired(err)
}

// revokeForReuse revokes the session of a reused refresh token with reason
// refresh_reuse. The flow has no AuthContext, so the observation runs as the
// section 10.1 acting profile of the session's principal.
func (s *SessionService) revokeForReuse(ctx context.Context, tx pgx.Tx, q usersdb.Querier, sessionID int64) error {
	sess, err := q.GetSessionByID(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("sessions: load reused session: %w", err)
	}
	actCtx, err := withFallbackActor(ctx, tx, sess.PrincipalID, sess.ID)
	if err != nil {
		return err
	}
	slog.WarnContext(ctx, "sessions: refresh token reuse; revoking session", "session_uuid", sess.Uuid.String())
	return s.revokeSessionInTx(actCtx, tx, q, sess.ID, SessionRevokeRefreshReuse)
}

// ---------------------------------------------------------------------------
// handoff
// ---------------------------------------------------------------------------

// ExchangeHandoff redeems a login_handoff code (decision U7) once: it
// consumes the challenge, checks its session is live, mints a refresh lineage
// for the tab and lands: on the challenge's profile when it carries one
// (landHandoff), else, for a non-delegated session only, by the landing chain (the session's factor credential's
// default profile, the user's default, the personal profile, the only
// available profile) with the app's invite-only gate. The `login` observation
// was written when the session was created (CreateSessionInTx, DelegateInTx).
//
// The code of an OIDC sign-in carries a host session, which gets its host
// cookie here (TokenResponse.HostCookie) when it has none and the host serves
// authorize for client apps; the code of an authorize call carries a delegated
// child session, so the token it yields has the child's app slug as aud and
// the child's uuid as sid, and the child's parent must still be live.
//
// The code is bound to the browser that started the flow: the challenge stored
// with it is the SHA-256 of a verifier only that browser holds, and the exchange
// must present the verifier. The verifier is checked, in constant time, inside
// the same transaction as the consumption.
//
// The code is single use: every redemption attempt that reaches a matching
// code spends it, whatever the outcome (a wrong or malformed verifier, a dead
// session, a refusing app gate, an unavailable profile, a success), except an
// internal error, which rolls the consumption back so a transient failure does
// not burn a code a correct client could still redeem. A refusal commits the
// consumption and nothing else: no refresh lineage, no host cookie, no
// observation. A request with no verifier is refused before the code is read
// and leaves it usable.
//
// Errors: ErrInvalidCredentials for an unknown, expired or spent code, a
// missing, malformed or wrong verifier, or a code with no session
// (indistinguishable); ErrSessionRevoked when the session, or a delegated
// child's parent, is not live; ProfileUnavailable when the challenge's profile
// is not available or not admitted by the app gate, or a delegated child's
// code carries no profile; ErrAppLoginNotGranted when
// the app's invite-only gate admits none of the session's profiles; the app
// gate's step-up action when it demands one.
func (s *SessionService) ExchangeHandoff(ctx context.Context, code, verifier string) (TokenResponse, error) {
	if verifier == "" {
		return TokenResponse{}, ErrInvalidCredentials
	}
	var (
		resp TokenResponse
		// refused is the refusal of a consumed code. The closure records it and
		// returns nil, so the transaction commits the consumption, and it is
		// returned after the commit. It is set only before any other write.
		refused error
	)
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		q := s.usersQ(tx)
		ch, err := s.challenges.ConsumeTokenInTx(ctx, tx, ChallengeLoginHandoff, code)
		if err != nil {
			if errors.Is(err, ErrInvalidCode) {
				return ErrInvalidCredentials
			}
			return err
		}
		if !localauth.VerifyHandoff(verifier, ch.BindingHash) {
			refused = ErrInvalidCredentials
			return nil
		}
		if ch.SessionID == 0 {
			refused = ErrInvalidCredentials
			return nil
		}
		sess, err := q.GetSessionByID(ctx, ch.SessionID)
		if err != nil {
			return fmt.Errorf("sessions: load session: %w", err)
		}
		if live, err := s.sessionLive(ctx, q, sess); err != nil {
			return err
		} else if !live {
			refused = ErrSessionRevoked
			return nil
		}
		sc, err := s.loadSessionContext(ctx, tx, sess)
		if err != nil {
			return err
		}
		user, err := q.GetUserByEntityID(ctx, sess.PrincipalID)
		if err != nil {
			return fmt.Errorf("sessions: load user: %w", err)
		}
		landed, views, refusal, err := s.landHandoff(ctx, tx, q, sc, sess, user, ch.ProfileID)
		if err != nil {
			return err
		}
		if refusal != nil {
			refused = refusal
			return nil
		}
		refresh, err := s.mintRefreshInTx(ctx, q, sess, uuid.New())
		if err != nil {
			return err
		}
		resp, err = s.tokenResponse(sc, landed, views, &refresh.token)
		if err != nil {
			return err
		}
		resp.hostCookie, err = s.issueHostCookieOnceInTx(ctx, q, sc)
		return err
	})
	if err != nil {
		return TokenResponse{}, err
	}
	if refused != nil {
		return TokenResponse{}, refused
	}
	return resp, nil
}

// landHandoff chooses the profile a redeemed handoff acts as. A code that
// carries a profile (a delegated code: the profile the host token acted as and
// the confirmation named) lands on exactly that profile when it is available
// to the session and admitted by the app gate; otherwise refusal is
// ProfileUnavailable and nothing else is tried, because a fallback could land
// on a profile broader than the confirmed one. A delegated child's code with no
// profile is refused as ProfileUnavailable("not_held") too: the landing chain
// never runs for a delegated child. A non-delegated code (an OIDC sign-in) runs
// the landing chain with the app's invite-only gate, whose refusal is
// ErrAppLoginNotGranted. A step-up action the app gate demands is a
// refusal too. err is an internal error only. The caller commits the code's
// consumption on a non-nil refusal and rolls it back on a non-nil err.
func (s *SessionService) landHandoff(ctx context.Context, tx pgx.Tx, q usersdb.Querier, sc sessionContext, sess usersdb.Session, user usersdb.User, profileID int64) (landed *ProfileView, views []ProfileView, refusal, err error) {
	if profileID != 0 {
		views, err = s.sessionViews(ctx, tx, sc)
		if err != nil {
			refusal, err = gateRefusal(err)
			return nil, nil, refusal, err
		}
		v, ok := findViewByID(views, profileID)
		switch {
		case !ok:
			return nil, views, ProfileUnavailable("not_held"), nil
		case !v.Available:
			reason := "not_held"
			if v.Lock != nil {
				reason = v.Lock.Reason
			}
			return nil, views, ProfileUnavailable(reason), nil
		}
		return &v, views, nil, nil
	}
	if sess.ParentSessionID.Valid {
		return nil, nil, ProfileUnavailable("not_held"), nil
	}
	credDefault, err := factorDefaultProfile(ctx, q, sess.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	landed, views, err = s.land(ctx, tx, sc, landingInput{
		credentialDefaultProfileID: credDefault,
		userDefaultProfileID:       user.DefaultProfileID.Int64,
	})
	if err != nil {
		refusal, err = gateRefusal(err)
		return nil, nil, refusal, err
	}
	if landed == nil && sc.inviteOnly && !anyAvailable(views) && anyGateLocked(views) {
		return nil, nil, ErrAppLoginNotGranted, nil
	}
	return landed, views, nil, nil
}

// gateRefusal splits an error from listing the session's profiles: the step-up
// action the app's login gate demands is a refusal, anything else is an
// internal error.
func gateRefusal(err error) (refusal, internal error) {
	if isStepUpRequired(err) {
		return err, nil
	}
	return nil, err
}

// factorDefaultProfile returns the default_profile_id of the session's first
// factor credential that has one, else 0.
func factorDefaultProfile(ctx context.Context, q usersdb.Querier, sessionID int64) (int64, error) {
	factors, err := q.ListSessionFactors(ctx, sessionID)
	if err != nil {
		return 0, fmt.Errorf("sessions: list factors: %w", err)
	}
	for _, f := range factors {
		cred, err := q.GetCredentialByID(ctx, f.SessionFactor.CredentialID)
		if err != nil {
			return 0, fmt.Errorf("sessions: load factor credential: %w", err)
		}
		if cred.DefaultProfileID.Valid {
			return cred.DefaultProfileID.Int64, nil
		}
	}
	return 0, nil
}

// ---------------------------------------------------------------------------
// client credentials
// ---------------------------------------------------------------------------

// ClientCredentialsInput is the input of ClientCredentials.
type ClientCredentialsInput struct {
	ClientID     string
	ClientSecret string
	// ProfileUUID optionally names the profile; otherwise the credential's
	// default profile, else the principal's personal profile.
	ProfileUUID uuid.UUID
	// AppSlug optionally names the token's audience app.
	AppSlug string
}

// ClientCredentials runs grant_type=client_credentials: it verifies an
// api_key credential, checks credential_profile_availability for the
// profile, and issues a `cid` token (AUTH_CLIENT_CREDENTIALS_TTL, amr
// ["swk"], acr the kind's base_acr). It creates no session and writes no
// observation. A request naming an app takes that app's slug as the token's
// audience and runs the app's invite-only `login` gate for the acting profile
// before issuing, as sign-in does (the client-credentials audience gate's
// mint-time half); a request naming no app takes the default audience.
// Errors: ErrInvalidCredentials for an unknown, revoked or expired client id
// or a wrong secret; an invalid-input error on app for an unknown or archived
// app; ErrAppLoginNotGranted when the app's gate refuses the profile, or the
// step-up action when the gate needs stronger or fresher factors; the
// profile's unavailability (ProfileUnavailable).
func (s *SessionService) ClientCredentials(ctx context.Context, in ClientCredentialsInput) (TokenResponse, error) {
	if s.signer == nil {
		return TokenResponse{}, errors.New("sessions: no token signer configured")
	}
	row, err := s.q.GetActiveAPIKeyByClientID(ctx, in.ClientID)
	if errors.Is(err, pgx.ErrNoRows) {
		TokenMatchesHash(in.ClientSecret, dummySecretHash)
		return TokenResponse{}, ErrInvalidCredentials
	}
	if err != nil {
		return TokenResponse{}, fmt.Errorf("sessions: look up client: %w", err)
	}
	if !TokenMatchesHash(in.ClientSecret, row.SecretHash) {
		return TokenResponse{}, ErrInvalidCredentials
	}
	cred := row.Credential

	kind, err := s.q.GetCredentialKind(ctx, cred.Kind)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("sessions: load credential kind: %w", err)
	}

	audience := s.cfg.DefaultAudience
	var gate appGate
	if slug := strings.TrimSpace(in.AppSlug); slug != "" {
		app, err := s.coreQ.GetAppBySlug(ctx, slug)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && app.ArchivedAt != nil) {
			return TokenResponse{}, invalidField("app", "users.app_unknown", "unknown app")
		}
		if err != nil {
			return TokenResponse{}, fmt.Errorf("sessions: resolve app: %w", err)
		}
		audience = slug
		if app.InviteOnly {
			gate = s.credentialGate(cred.PrincipalID, cred.ID, kind.BaseAcr, app.ID)
		}
	}

	views, err := loadProfileViews(ctx, s.pool, viewScope{principalID: cred.PrincipalID, credentialID: cred.ID}, gate)
	if err != nil {
		return TokenResponse{}, err
	}
	var (
		profile ProfileView
		ok      bool
	)
	switch {
	case in.ProfileUUID != uuid.Nil:
		profile, ok = findView(views, in.ProfileUUID)
	case cred.DefaultProfileID.Valid:
		profile, ok = findViewByID(views, cred.DefaultProfileID.Int64)
	default:
		for _, v := range views {
			if v.Kind == ProfileKindPersonal {
				profile, ok = v, true
				break
			}
		}
	}
	if !ok {
		return TokenResponse{}, ProfileUnavailable("not_held")
	}
	if !profile.Available {
		return TokenResponse{}, unavailableError(profile)
	}

	principal, err := s.coreQ.GetEntityByID(ctx, cred.PrincipalID)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("sessions: load principal: %w", err)
	}
	token, exp, err := localauth.IssueClientCredentialsToken(s.signer, localauth.ClientCredentialsTokenParams{
		Issuer:         s.cfg.Issuer,
		Audience:       audience,
		PrincipalUUID:  principal.Uuid,
		CredentialUUID: cred.Uuid,
		ProfileUUID:    profile.UUID,
		ACR:            kind.BaseAcr,
		TTL:            s.cfg.ClientCredentialsTTL,
	}, s.now())
	if err != nil {
		return TokenResponse{}, fmt.Errorf("sessions: issue client-credentials token: %w", err)
	}
	if err := s.q.TouchCredentialLastUsed(ctx, cred.ID); err != nil {
		return TokenResponse{}, fmt.Errorf("sessions: touch credential: %w", err)
	}
	return TokenResponse{
		AccessToken: &token,
		TokenType:   tokenTypeBearer,
		ExpiresIn:   int64(exp.Sub(s.now()).Round(time.Second) / time.Second),
		Profile:     &profile,
		Profiles:    []ProfileView{profile},
	}, nil
}

// credentialGate is the invite-only `login` gate of app appID for a
// client-credentials token about to be issued: Authorize(ctx-with-candidate,
// "login", &appID) with the API key as the credential, its kind's base_acr as
// the assurance and the issue time as auth_time, exactly as the
// authenticator re-runs it on every request the token makes. An absent
// authorizer admits nobody.
func (s *SessionService) credentialGate(principalID, credentialID int64, acr int16, appID int64) appGate {
	return func(ctx context.Context, profileID int64) (bool, error) {
		if s.az == nil {
			return false, nil
		}
		// WHY no system-actor marker: the candidate is the API key's own
		// principal acting as one of its profiles. IMPLIES: the gate is
		// evaluated with the engine's assurance and owning-party gates applied
		// to that credential.
		candidate := opctx.WithAuthContext(ctx, opctx.AuthContext{
			PrincipalID:  principalID,
			ProfileID:    profileID,
			CredentialID: credentialID,
			ACR:          acr,
			AuthTime:     s.now(),
		})
		err := s.az.Authorize(candidate, opLoginApp, &appID)
		switch {
		case err == nil:
			return true, nil
		case errors.Is(err, apiresp.ErrForbidden), errors.Is(err, apiresp.ErrUnauthenticated):
			return false, nil
		case isStepUpRequired(err):
			return false, err
		default:
			return false, fmt.Errorf("sessions: app gate: %w", err)
		}
	}
}

// ---------------------------------------------------------------------------
// authenticated session routes
// ---------------------------------------------------------------------------

// liveSession loads a live session by id (ErrSessionRevoked otherwise). A
// delegated child whose parent is revoked or expired is not live.
func (s *SessionService) liveSession(ctx context.Context, q usersdb.Querier, sessionID int64) (usersdb.Session, error) {
	if sessionID <= 0 {
		return usersdb.Session{}, ErrSessionRevoked
	}
	sess, err := q.GetSessionByID(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return usersdb.Session{}, ErrSessionRevoked
	}
	if err != nil {
		return usersdb.Session{}, fmt.Errorf("sessions: load session: %w", err)
	}
	if live, err := s.sessionLive(ctx, q, sess); err != nil {
		return usersdb.Session{}, err
	} else if !live {
		return usersdb.Session{}, ErrSessionRevoked
	}
	return sess, nil
}

// SessionInfo is the current session, the profile its token acts as, and the
// principal's profiles with their availability.
type SessionInfo struct {
	Session  *SessionView  `json:"session"`
	Profile  *ProfileView  `json:"profile"`
	Profiles []ProfileView `json:"profiles"`
}

// Current returns the session and profile views for the caller's session
// (GET /v1/session). profileUUID is the profile the access token acts as.
func (s *SessionService) Current(ctx context.Context, sessionID int64, profileUUID uuid.UUID) (SessionInfo, error) {
	sess, err := s.liveSession(ctx, s.q, sessionID)
	if err != nil {
		return SessionInfo{}, err
	}
	sc, err := s.loadSessionContext(ctx, s.pool, sess)
	if err != nil {
		return SessionInfo{}, err
	}
	views, err := s.sessionViews(ctx, s.pool, sc)
	if err != nil {
		return SessionInfo{}, err
	}
	info := SessionInfo{Session: sessionView(sess), Profiles: views}
	if v, ok := findView(views, profileUUID); ok {
		info.Profile = &v
	}
	return info, nil
}

// Switch issues an access token for the same session acting as profileUUID
// (POST /v1/session/switch). It writes nothing: the active profile rides on
// the token. The profile must be available to the session (and admitted by
// an invite-only app); otherwise ProfileUnavailable or ErrAppLoginNotGranted.
// An impersonation session cannot switch (ErrImpersonationNotAllowed): its
// only profile is the impersonated one.
func (s *SessionService) Switch(ctx context.Context, sessionID int64, profileUUID uuid.UUID) (TokenResponse, error) {
	sess, err := s.liveSession(ctx, s.q, sessionID)
	if err != nil {
		return TokenResponse{}, err
	}
	if sess.ImpersonatorSessionID.Valid {
		return TokenResponse{}, ErrImpersonationNotAllowed
	}
	sc, err := s.loadSessionContext(ctx, s.pool, sess)
	if err != nil {
		return TokenResponse{}, err
	}
	views, err := s.sessionViews(ctx, s.pool, sc)
	if err != nil {
		return TokenResponse{}, err
	}
	profile, ok := findView(views, profileUUID)
	if !ok {
		return TokenResponse{}, ProfileUnavailable("not_held")
	}
	if !profile.Available {
		return TokenResponse{}, unavailableError(profile)
	}
	return s.tokenResponse(sc, &profile, views, nil)
}

// Fork mints a new refresh lineage for the caller's session (POST
// /v1/session/fork, a new tab) and returns a token response acting as the
// caller's current profile, which the authentication middleware found
// available on this request. No observation.
func (s *SessionService) Fork(ctx context.Context, sessionID int64, profileUUID uuid.UUID) (TokenResponse, error) {
	var resp TokenResponse
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		q := s.usersQ(tx)
		sess, err := s.liveSession(ctx, q, sessionID)
		if err != nil {
			return err
		}
		if sess.ImpersonatorSessionID.Valid {
			// An impersonation token carries no refresh token and is
			// renewed through /v1/impersonations, not refreshed.
			return ErrImpersonationNotAllowed
		}
		sc, err := s.loadSessionContext(ctx, tx, sess)
		if err != nil {
			return err
		}
		views, err := s.sessionViews(ctx, tx, sc)
		if err != nil {
			return err
		}
		profile, ok := findView(views, profileUUID)
		if !ok {
			return ProfileUnavailable("not_held")
		}
		if !profile.Available {
			return unavailableError(profile)
		}
		refresh, err := s.mintRefreshInTx(ctx, q, sess, uuid.New())
		if err != nil {
			return err
		}
		resp, err = s.tokenResponse(sc, &profile, views, &refresh.token)
		return err
	})
	if err != nil {
		return TokenResponse{}, err
	}
	return resp, nil
}

// Logout revokes the caller's session with reason logout, and its
// impersonation and delegated children with parent_revoked, writing a `revoke`
// `session` observation for each. A delegated child's logout (an in-app
// logout) ends that child only: its parent and its sibling children stay live.
// A host session's logout ends every app session delegated from it and
// removes its host cookie reference. ctx carries the caller's AuthContext.
func (s *SessionService) Logout(ctx context.Context, sessionID int64) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		q := s.usersQ(tx)
		if err := s.revokeSessionInTx(ctx, tx, q, sessionID, SessionRevokeLogout); err != nil {
			return err
		}
		if _, err := q.DeleteHostSessionCookie(ctx, sessionID); err != nil {
			return fmt.Errorf("sessions: remove host cookie: %w", err)
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// step-up
// ---------------------------------------------------------------------------

// stepUpSession loads the caller's session for a step-up; an impersonation
// session cannot step up (its factors are the impersonated holder's).
func (s *SessionService) stepUpSession(ctx context.Context, sessionID int64) (usersdb.Session, error) {
	sess, err := s.liveSession(ctx, s.q, sessionID)
	if err != nil {
		return usersdb.Session{}, err
	}
	if sess.ImpersonatorSessionID.Valid {
		return usersdb.Session{}, ErrStepUpRequired
	}
	return sess, nil
}

// StepUpPassword re-verifies a password of the session's principal (U8): the
// password credential is added (or re-verified) as a factor, acr is
// recomputed, auth_time is set to now, an `update` `session` observation is
// written, and a fresh access token acting as profileUUID is returned (no
// refresh token). A wrong password, or a principal without a password, is
// ErrStepUpRequired. ctx carries the caller's AuthContext.
func (s *SessionService) StepUpPassword(ctx context.Context, sessionID int64, profileUUID uuid.UUID, password string) (TokenResponse, error) {
	sess, err := s.stepUpSession(ctx, sessionID)
	if err != nil {
		return TokenResponse{}, err
	}
	passwords, err := s.q.ListActivePasswordsByPrincipal(ctx, sess.PrincipalID)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("sessions: list passwords: %w", err)
	}
	if len(passwords) == 0 {
		_, _ = localauth.VerifyPassword(password, dummyPasswordHash)
		return TokenResponse{}, ErrStepUpRequired
	}
	var matched int64
	for _, p := range passwords {
		ok, err := localauth.VerifyPassword(password, p.Hash)
		if err != nil {
			return TokenResponse{}, fmt.Errorf("sessions: verify password: %w", err)
		}
		if ok {
			matched = p.Credential.ID
			break
		}
	}
	if matched == 0 {
		return TokenResponse{}, ErrStepUpRequired
	}
	return s.addFactor(ctx, sess.ID, matched, profileUUID)
}

// stepUpIdentifier resolves the email identifier a step-up code goes to: the
// given email when it is one of the principal's identifiers, else the
// principal's primary email. It returns the identifier and its active
// email_otp credential, or ErrStepUpRequired when there is none.
func (s *SessionService) stepUpIdentifier(ctx context.Context, principalID int64, email string) (usersdb.UserIdentifier, usersdb.Credential, error) {
	var (
		identifier usersdb.UserIdentifier
		err        error
	)
	if canon := CanonicalizeEmail(email); canon != "" {
		identifier, err = s.q.GetIdentifierByKindValue(ctx, usersdb.GetIdentifierByKindValueParams{
			Kind: IdentifierKindEmail, ValueCanon: canon,
		})
	} else {
		identifier, err = s.q.GetPrimaryEmailByUser(ctx, principalID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return usersdb.UserIdentifier{}, usersdb.Credential{}, ErrStepUpRequired
	}
	if err != nil {
		return usersdb.UserIdentifier{}, usersdb.Credential{}, fmt.Errorf("sessions: look up identifier: %w", err)
	}
	if identifier.UserID != principalID {
		return usersdb.UserIdentifier{}, usersdb.Credential{}, ErrStepUpRequired
	}
	otp, err := s.q.GetActiveEmailOTPByIdentifier(ctx, identifier.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return usersdb.UserIdentifier{}, usersdb.Credential{}, ErrStepUpRequired
	}
	if err != nil {
		return usersdb.UserIdentifier{}, usersdb.Credential{}, fmt.Errorf("sessions: look up email_otp: %w", err)
	}
	return identifier, otp.Credential, nil
}

// StepUpEmailCodeRequest mints a step_up code bound to the session and the
// email identifier (email, else the primary email) and emails it. A request
// inside the cooldown is silently skipped. No email_otp credential for the
// identifier is ErrStepUpRequired.
func (s *SessionService) StepUpEmailCodeRequest(ctx context.Context, sessionID int64, email string) error {
	sess, err := s.stepUpSession(ctx, sessionID)
	if err != nil {
		return err
	}
	identifier, _, err := s.stepUpIdentifier(ctx, sess.PrincipalID, email)
	if err != nil {
		return err
	}
	var issued IssuedChallenge
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		issued, err = s.challenges.IssueCodeInTx(ctx, tx, IssueCodeInput{
			Kind:    ChallengeStepUp,
			Subject: Subject{PrincipalID: sess.PrincipalID, IdentifierID: identifier.ID, SessionID: sess.ID},
		})
		return err
	})
	if errors.Is(err, ErrChallengeCooldown) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.challenges.DeliverCode(ctx, identifier.ValueCanon, ChallengeStepUp, issued.Code)
}

// StepUpEmailCodeVerify verifies a step_up code sent by
// StepUpEmailCodeRequest and adds the identifier's email_otp credential as a
// factor, as StepUpPassword does. A wrong, expired or exhausted code is
// ErrStepUpRequired.
func (s *SessionService) StepUpEmailCodeVerify(ctx context.Context, sessionID int64, profileUUID uuid.UUID, email, code string) (TokenResponse, error) {
	sess, err := s.stepUpSession(ctx, sessionID)
	if err != nil {
		return TokenResponse{}, err
	}
	identifier, otp, err := s.stepUpIdentifier(ctx, sess.PrincipalID, email)
	if err != nil {
		if errors.Is(err, ErrStepUpRequired) {
			burnCompare(code)
		}
		return TokenResponse{}, err
	}
	if _, err := s.challenges.VerifyCode(ctx, VerifyCodeInput{
		Kind:    ChallengeStepUp,
		Subject: Subject{PrincipalID: sess.PrincipalID, IdentifierID: identifier.ID, SessionID: sess.ID},
		Code:    code,
	}); err != nil {
		if errors.Is(err, ErrInvalidCode) {
			return TokenResponse{}, ErrStepUpRequired
		}
		return TokenResponse{}, err
	}
	return s.addFactor(ctx, sess.ID, otp.ID, profileUUID)
}

// AddFactorInTx adds (or re-verifies) a verified credential as a factor of
// the session (decision U8), recomputes acr and amr, sets auth_time to now
// and writes the `update` `session` observation. It does not commit. Task
// 006's OIDC step-up calls it with the oidc credential and the IdP's asserted
// acr. ctx must carry an AuthContext with an acting profile.
func (s *SessionService) AddFactorInTx(ctx context.Context, tx pgx.Tx, sessionID int64, f Factor) (usersdb.Session, error) {
	q := s.usersQ(tx)
	before, err := s.liveSession(ctx, q, sessionID)
	if err != nil {
		return usersdb.Session{}, err
	}
	if _, err := q.UpsertSessionFactor(ctx, usersdb.UpsertSessionFactorParams{
		SessionID: sessionID, CredentialID: f.CredentialID, AssertedAcr: assertedACR(f.AssertedACR),
	}); err != nil {
		return usersdb.Session{}, fmt.Errorf("sessions: add factor: %w", err)
	}
	after, err := s.refreshAssurance(ctx, q, sessionID, s.now().UTC())
	if err != nil {
		return usersdb.Session{}, err
	}
	if err := observeInTx(ctx, s.obs, tx, opUpdate, resourceSession, after.PrincipalID, sessionAudit(before), sessionAudit(after)); err != nil {
		return usersdb.Session{}, err
	}
	return after, nil
}

// addFactor runs AddFactorInTx in its own transaction and returns a fresh
// access token acting as profileUUID (no refresh token).
func (s *SessionService) addFactor(ctx context.Context, sessionID, credentialID int64, profileUUID uuid.UUID) (TokenResponse, error) {
	var resp TokenResponse
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		sess, err := s.AddFactorInTx(ctx, tx, sessionID, Factor{CredentialID: credentialID})
		if err != nil {
			return err
		}
		resp, err = s.TokenForSessionInTx(ctx, tx, sess, profileUUID)
		return err
	})
	if err != nil {
		return TokenResponse{}, err
	}
	return resp, nil
}

// TokenForSessionInTx returns a token response (no refresh token) for the
// session acting as profileUUID, which must be available to it. Task 006's
// OIDC step-up uses it after AddFactorInTx.
func (s *SessionService) TokenForSessionInTx(ctx context.Context, tx pgx.Tx, sess usersdb.Session, profileUUID uuid.UUID) (TokenResponse, error) {
	sc, err := s.loadSessionContext(ctx, tx, sess)
	if err != nil {
		return TokenResponse{}, err
	}
	views, err := s.sessionViews(ctx, tx, sc)
	if err != nil {
		return TokenResponse{}, err
	}
	profile, ok := findView(views, profileUUID)
	if !ok {
		return TokenResponse{}, ProfileUnavailable("not_held")
	}
	if !profile.Available {
		return TokenResponse{}, unavailableError(profile)
	}
	return s.tokenResponse(sc, &profile, views, nil)
}

// ---------------------------------------------------------------------------
// session list and revocation (self-service and principal administration)
// ---------------------------------------------------------------------------

// SessionSummary is one live session of a principal.
type SessionSummary struct {
	ID            int64     `json:"-"`
	UUID          uuid.UUID `json:"uuid"`
	AppID         int64     `json:"-"`
	ACR           int16     `json:"acr"`
	AMR           []string  `json:"amr"`
	AuthTime      time.Time `json:"auth_time"`
	CreatedAt     time.Time `json:"created_at"`
	LastSeenAt    time.Time `json:"last_seen_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	Impersonating bool      `json:"impersonating"`
}

// ListSessions returns the principal's live (unrevoked, unexpired) sessions,
// most recently seen first. It does not authorize.
func (s *SessionService) ListSessions(ctx context.Context, principalID int64) ([]SessionSummary, error) {
	rows, err := s.q.ListLiveSessionsByPrincipal(ctx, principalID)
	if err != nil {
		return nil, fmt.Errorf("sessions: list sessions: %w", err)
	}
	out := make([]SessionSummary, len(rows))
	for i, r := range rows {
		amr := r.Amr
		if amr == nil {
			amr = []string{}
		}
		out[i] = SessionSummary{
			ID: r.ID, UUID: r.Uuid, AppID: r.AppID.Int64, ACR: r.Acr, AMR: amr,
			AuthTime: r.AuthTime.Time.UTC(), CreatedAt: r.CreatedAt.Time.UTC(),
			LastSeenAt: r.LastSeenAt.Time.UTC(), ExpiresAt: r.ExpiresAt.Time.UTC(),
			Impersonating: r.ImpersonatorSessionID.Valid,
		}
	}
	return out, nil
}

// RevokeSessionInTx revokes one session of principalID, addressed by uuid,
// with reason (a sessions.revoke_reason value, typically logout for
// self-service or admin). A session that does not exist, belongs to another
// principal or is already revoked is apiresp.ErrNotFound (masking). Its
// impersonation children end with parent_revoked. It does not authorize and
// does not commit; ctx must carry an AuthContext with an acting profile.
func (s *SessionService) RevokeSessionInTx(ctx context.Context, tx pgx.Tx, principalID int64, sessionUUID uuid.UUID, reason string) error {
	if !validSessionRevokeReasons[reason] {
		return invalidField("reason", "users.revoke_reason_invalid", "unsupported revoke reason")
	}
	q := s.usersQ(tx)
	sess, err := q.GetSessionByUUID(ctx, sessionUUID)
	if errors.Is(err, pgx.ErrNoRows) {
		return apiresp.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("sessions: load session: %w", err)
	}
	if sess.PrincipalID != principalID || sess.RevokedAt != nil {
		return apiresp.ErrNotFound
	}
	return s.revokeSessionInTx(ctx, tx, q, sess.ID, reason)
}

// RevokePrincipalSessionsInTx revokes every unrevoked session of the
// principal with reason (principal_disabled when task 007 disables a
// principal) and ends their impersonation children, writing a `revoke`
// `session` observation for each. It returns how many sessions it revoked.
// It does not authorize and does not commit; ctx must carry an AuthContext
// with an acting profile.
func (s *SessionService) RevokePrincipalSessionsInTx(ctx context.Context, tx pgx.Tx, principalID int64, reason string) (int, error) {
	if !validSessionRevokeReasons[reason] {
		return 0, invalidField("reason", "users.revoke_reason_invalid", "unsupported revoke reason")
	}
	q := s.usersQ(tx)
	revoked, err := q.RevokeSessionsByPrincipal(ctx, usersdb.RevokeSessionsByPrincipalParams{
		PrincipalID: principalID, RevokeReason: pgtype.Text{String: reason, Valid: true},
	})
	if err != nil {
		return 0, fmt.Errorf("sessions: revoke principal sessions: %w", err)
	}
	if err := s.afterRevoke(ctx, tx, q, revoked); err != nil {
		return 0, err
	}
	return len(revoked), nil
}
