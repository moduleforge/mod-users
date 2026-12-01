package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/moduleforge/core-api/apiresp"
	"github.com/moduleforge/core-api/opctx"

	"github.com/moduleforge/mod-users/api/internal/config"
	"github.com/moduleforge/mod-users/api/internal/useraction"
)

// gateAuthorizer records the last Authorize call and answers err.
type gateAuthorizer struct {
	err    error
	calls  int
	op     string
	target *int64
	ac     opctx.AuthContext
}

func (g *gateAuthorizer) Authorize(ctx context.Context, op string, target *int64) error {
	g.calls++
	g.op, g.target = op, target
	g.ac, _ = opctx.Auth(ctx)
	return g.err
}

func inviteOnlySession() livenessResult {
	res := liveSession()
	res.InviteOnly = true
	return res
}

func TestAuthenticate_InviteOnlyAppGate(t *testing.T) {
	s, v, _ := newTestKeys(t)
	tok, _ := issueSession(t, s, nil)

	t.Run("an app that is not invite-only never reaches the authorizer", func(t *testing.T) {
		az := &gateAuthorizer{err: apiresp.ErrForbidden}
		a := newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: liveSession()})
		a.SetAppGate(az)
		if _, err := a.Authenticate(bearerRequest(tok)); err != nil {
			t.Fatalf("Authenticate: %v", err)
		}
		if az.calls != 0 {
			t.Errorf("authorizer called %d times for a public app", az.calls)
		}
	})

	t.Run("a login grant on the app admits the acting profile", func(t *testing.T) {
		az := &gateAuthorizer{}
		a := newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: inviteOnlySession()})
		a.SetAppGate(az)
		if _, err := a.Authenticate(bearerRequest(tok)); err != nil {
			t.Fatalf("Authenticate: %v", err)
		}
		if az.calls != 1 || az.op != "login" || az.target == nil || *az.target != 51 {
			t.Errorf("authorizer got op %q target %v (%d calls), want login on app 51", az.op, az.target, az.calls)
		}
		if az.ac.ProfileID != 31 || az.ac.PrincipalID != 21 || az.ac.SessionID != 11 {
			t.Errorf("candidate AuthContext = %+v, want the acting profile 31 of principal 21 in session 11", az.ac)
		}
	})

	for name, build := range map[string]func() *Authenticator{
		"a denial": func() *Authenticator {
			a := newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: inviteOnlySession()})
			a.SetAppGate(&gateAuthorizer{err: apiresp.ErrForbidden})
			return a
		},
		"no authorizer": func() *Authenticator {
			return newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: inviteOnlySession()})
		},
	} {
		t.Run(name+" is profile_unavailable with the gate's lock reason", func(t *testing.T) {
			_, err := build().Authenticate(bearerRequest(tok))
			var nl *NotLiveError
			if !errors.Is(err, ErrNotLive) || !errors.As(err, &nl) {
				t.Fatalf("err = %v, want a NotLiveError", err)
			}
			if nl.Code() != CodeProfileUnavailable || nl.LockReason() != "app_login_not_granted" {
				t.Errorf("code %q reason %q, want profile_unavailable with app_login_not_granted", nl.Code(), nl.LockReason())
			}
		})
	}

	t.Run("an engine fault is not a denial", func(t *testing.T) {
		fault := errors.New("database down")
		a := newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: inviteOnlySession()})
		a.SetAppGate(&gateAuthorizer{err: fault})
		_, err := a.Authenticate(bearerRequest(tok))
		if !errors.Is(err, fault) || errors.Is(err, ErrNotLive) {
			t.Fatalf("err = %v, want the fault propagated (a 500), not a 401", err)
		}
	})

	t.Run("a step-up refusal propagates as the action-required error, not a 500", func(t *testing.T) {
		stepUp := apiresp.ActionRequired(useraction.StepUpRequired, "Confirm your identity to continue.", "/step-up", nil)
		a := newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: inviteOnlySession()})
		a.SetAppGate(&gateAuthorizer{err: fmt.Errorf("authz: login needs stronger authentication: %w", stepUp)})
		_, err := a.Authenticate(bearerRequest(tok))
		if !errors.Is(err, stepUp) || errors.Is(err, ErrNotLive) {
			t.Fatalf("err = %v, want the step-up error propagated, not a denial", err)
		}
		var action *apiresp.ActionRequiredError
		if !errors.As(err, &action) || action.Action().Code != "users.step_up_required" {
			t.Fatalf("err = %v, want an action-required error with code users.step_up_required", err)
		}

		rec := httptest.NewRecorder()
		writeAuthError(rec, bearerRequest(tok), err)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "users.step_up_required") {
			t.Errorf("writeAuthError = %d %s, want 409 users.step_up_required", rec.Code, rec.Body.String())
		}
	})
}

// A client-credentials token is gated on every invite-only app among its
// audience values (the use-time half of the client-credentials audience
// gate), as the credential: the candidate carries the credential id.
func TestAuthenticate_ClientCredentialsAudienceGate(t *testing.T) {
	s, v, _ := newTestKeys(t)
	tok, _, err := IssueClientCredentialsToken(s, ClientCredentialsTokenParams{
		Issuer: testIssuer, Audience: "billing", PrincipalUUID: uuid.New(),
		CredentialUUID: uuid.New(), ProfileUUID: uuid.New(), ACR: 1, TTL: time.Minute,
	}, time.Now())
	if err != nil {
		t.Fatalf("IssueClientCredentialsToken: %v", err)
	}
	cid := func(gateApps ...int64) *stubLiveness {
		return &stubLiveness{res: livenessResult{
			Status: "ok", CredentialID: 9, PrincipalID: 8, ProfileID: 7, ACR: 1,
			Audience: audienceFacts{Registered: true}, GateAppIDs: gateApps,
		}}
	}

	t.Run("an audience app that is not invite-only is not gated", func(t *testing.T) {
		az := &gateAuthorizer{err: apiresp.ErrForbidden}
		a := newTestAuthenticator(v, config.AuthConfig{}, cid())
		a.SetAppGate(az)
		if _, err := a.Authenticate(bearerRequest(tok)); err != nil {
			t.Fatalf("Authenticate: %v", err)
		}
		if az.calls != 0 {
			t.Errorf("authorizer called %d times", az.calls)
		}
	})

	t.Run("a granted credential passes, gated as the credential", func(t *testing.T) {
		az := &gateAuthorizer{}
		a := newTestAuthenticator(v, config.AuthConfig{}, cid(61))
		a.SetAppGate(az)
		if _, err := a.Authenticate(bearerRequest(tok)); err != nil {
			t.Fatalf("Authenticate: %v", err)
		}
		if az.calls != 1 || az.op != "login" || az.target == nil || *az.target != 61 {
			t.Errorf("authorizer got op %q target %v (%d calls), want login on app 61", az.op, az.target, az.calls)
		}
		if az.ac.CredentialID != 9 || az.ac.SessionID != 0 || az.ac.ProfileID != 7 || az.ac.PrincipalID != 8 {
			t.Errorf("candidate AuthContext = %+v, want credential 9 acting as profile 7", az.ac)
		}
	})

	t.Run("a removed grant refuses the next request", func(t *testing.T) {
		a := newTestAuthenticator(v, config.AuthConfig{}, cid(61))
		a.SetAppGate(&gateAuthorizer{err: apiresp.ErrForbidden})
		_, err := a.Authenticate(bearerRequest(tok))
		var nl *NotLiveError
		if !errors.As(err, &nl) || nl.LockReason() != "app_login_not_granted" {
			t.Fatalf("err = %v, want profile_unavailable app_login_not_granted", err)
		}
	})
}

// A registered client app's audience authenticates on the session routes
// only, and the Identity is marked so authorize can refuse it.
func TestAuthenticate_ClientAudienceOnSessionRoutesOnly(t *testing.T) {
	s, v, _ := newTestKeys(t)
	tok, _ := issueSession(t, s, func(p *SessionTokenParams) { p.Audience = "app-c" })
	clientRes := func() livenessResult {
		res := liveSession()
		res.Audience = audienceFacts{Registered: true, Client: true, LiveClient: true}
		return res
	}

	for _, cfg := range []config.AuthConfig{{}, {AcceptedAudiences: []string{"mod-users"}}} {
		live := &stubLiveness{res: clientRes()}
		a := newTestAuthenticator(v, cfg, live)
		id, err := a.AuthenticateSessionRoute(bearerRequest(tok))
		if err != nil {
			t.Fatalf("accepted %v: AuthenticateSessionRoute: %v", cfg.AcceptedAudiences, err)
		}
		if !id.ClientAudience {
			t.Errorf("accepted %v: Identity.ClientAudience = false", cfg.AcceptedAudiences)
		}
		if _, err := a.Authenticate(bearerRequest(tok)); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("accepted %v: Authenticate err = %v, want ErrInvalidToken", cfg.AcceptedAudiences, err)
		}

		for name, mw := range map[string]func(http.Handler) http.Handler{
			"requireAuth": NewRequireAuth(a), "requireSessionAuth": NewRequireSessionAuth(a),
		} {
			next := &recorder{}
			rec := httptest.NewRecorder()
			mw(next).ServeHTTP(rec, bearerRequest(tok))
			want := name == "requireSessionAuth"
			if next.called != want {
				t.Errorf("accepted %v, %s: next called = %v, want %v (status %d)", cfg.AcceptedAudiences, name, next.called, want, rec.Code)
			}
		}
	}

	// The host's own audience is not a client audience on the session routes.
	hostTok, _ := issueSession(t, s, nil)
	id, err := newTestAuthenticator(v, config.AuthConfig{}, &stubLiveness{res: liveSession()}).AuthenticateSessionRoute(bearerRequest(hostTok))
	if err != nil || id.ClientAudience {
		t.Fatalf("host token on a session route: id %+v err %v, want accepted and not a client audience", id, err)
	}
}
