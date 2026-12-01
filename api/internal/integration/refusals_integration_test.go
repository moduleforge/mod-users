//go:build integration

package integration

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/moduleforge/core-api/opctx"

	"github.com/moduleforge/mod-users/api/internal/config"
	"github.com/moduleforge/mod-users/api/internal/server"
	svc "github.com/moduleforge/mod-users/api/internal/service"
)

// A delegated child session never starts an impersonation, even for an
// operator account: the service refuses before any authorization or write,
// and the sessions trigger refuses a row that bypasses the service.
func TestImpersonation_DelegatedChildCannotStart(t *testing.T) {
	c := env.seedClient(t, false)
	opAcct := env.registerVerified(t)
	_, opProfile := env.makeOperator(t, opAcct)
	opUser := env.principalID(t, opAcct.Email)

	party := env.seedParty(t, "Imp Deleg "+uniq("p"))
	target := env.newMember(t, party)

	child := env.delegate(t, opAcct.tk.access(), c)
	childID := env.sessionID(t, child.Session.UUID)
	ctx := opctx.WithAuthContext(context.Background(), opctx.AuthContext{
		PrincipalID: opUser, ProfileID: opProfile, SessionID: childID, ACR: 1, AuthTime: time.Now(),
	})

	before := env.scanInt64(t, "session rows", `SELECT count(*) FROM mod_users.sessions`)
	_, err := env.imps.Start(ctx, svc.StartImpersonationInput{
		CallerSessionID: childID, ProfileUUID: parseUUID(target.profUUID), Reason: "from a delegated child",
	})
	if !errors.Is(err, svc.ErrImpersonationNotAllowed) {
		t.Fatalf("Start from a delegated child = %v, want ErrImpersonationNotAllowed", err)
	}
	if after := env.scanInt64(t, "session rows", `SELECT count(*) FROM mod_users.sessions`); after != before {
		t.Errorf("a refused start created %d session rows", after-before)
	}

	_, dbErr := env.pool.Exec(context.Background(), `
INSERT INTO mod_users.sessions (principal_id, acr, amr, auth_time, expires_at,
  impersonator_session_id, impersonated_profile_id, impersonation_reason, impersonator_profile_id)
VALUES ($1, 1, '{}', now(), now() + interval '5 minutes', $2, $3, 'direct', $4)`,
		target.userID, childID, target.profileID, opProfile)
	if dbErr == nil {
		t.Fatal("the sessions trigger accepted an impersonation of a delegated child")
	}
	if !svc.IsSessionInvariantError(dbErr) {
		t.Errorf("trigger error = %v, want a session invariant error", dbErr)
	}
}

// The dynamic CORS allow-list admits only an origin registered by an
// unarchived app.
func TestClientOriginCORS_ArchivedAppGetsNoHeaders(t *testing.T) {
	live := env.seedClient(t, false)
	gone := env.seedClient(t, false)

	cfg := &config.Config{DeployMode: config.DeployModeK8s, Server: config.ServerConfig{Addr: ":0"}}
	cfg.SetClientOriginLookup(server.NewClientOriginLookup(env.pool))
	_, r := server.New(cfg)
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	r.Post("/v1/auth/token", ok)

	call := func(method, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/v1/auth/token", nil)
		req.Header.Set("Origin", origin)
		if method == http.MethodOptions {
			req.Header.Set("Access-Control-Request-Method", http.MethodPost)
			req.Header.Set("Access-Control-Request-Headers", "authorization")
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	for _, method := range []string{http.MethodOptions, http.MethodPost} {
		if got := call(method, live.origin).Header().Get("Access-Control-Allow-Origin"); got != live.origin {
			t.Errorf("%s from a live app's origin: Allow-Origin = %q, want %q", method, got, live.origin)
		}
		if got := call(method, gone.origin).Header().Get("Access-Control-Allow-Origin"); got != gone.origin {
			t.Errorf("%s before archiving: Allow-Origin = %q, want %q", method, got, gone.origin)
		}
	}

	env.exec(t, "archive app", `UPDATE entities SET archived_at = now() WHERE id = $1`, gone.id)

	for _, method := range []string{http.MethodOptions, http.MethodPost} {
		if got := call(method, gone.origin).Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("%s from an archived app's origin: Allow-Origin = %q, want none", method, got)
		}
		if got := call(method, live.origin).Header().Get("Access-Control-Allow-Origin"); got != live.origin {
			t.Errorf("%s from a live app's origin after another archived: Allow-Origin = %q, want %q", method, got, live.origin)
		}
	}
}
