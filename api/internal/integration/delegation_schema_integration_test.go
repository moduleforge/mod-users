//go:build integration

package integration

// Delegated child sessions, registered client origins and host-cookie digests
// at the schema level: sessions are inserted directly so each database
// invariant is exercised on its own.
//
//	child invariants raise MF101                    TestDelegationSchema_SessionInvariants
//	one live child per (parent, app)                TestDelegationSchema_OneLiveChildPerPair
//	re-open after the child expired                 TestDelegationSchema_ReopenAfterChildExpired
//	bulk revoke of one parent's children            TestDelegationSchema_RevokeDelegatedChildren
//	live reads hide children of dead parents        TestDelegationSchema_LiveReadsHideChildrenOfDeadParents
//	origin CHECK                                    TestDelegationSchema_OriginCheck
//	factor copy, host cookie digest, lookup         TestDelegationSchema_FactorCopyAndHostCookie

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	svc "github.com/moduleforge/mod-users/api/internal/service"
	db "github.com/moduleforge/mod-users/model/db"
)

// insertSessionRow inserts a session row directly and returns its id. parent,
// app and the impersonation fields are NULL when zero.
func (s *stack) insertSessionRow(principalID, appID, parentID int64, expires time.Duration) (int64, error) {
	var id int64
	err := s.pool.QueryRow(context.Background(),
		`INSERT INTO mod_users.sessions (principal_id, app_id, parent_session_id, acr, amr, auth_time, expires_at)
		 VALUES ($1, NULLIF($2, 0), NULLIF($3, 0), 1, ARRAY['pwd'], now(), now() + $4 * interval '1 second')
		 RETURNING id`,
		principalID, appID, parentID, int64(expires/time.Second)).Scan(&id)
	return id, err
}

func (s *stack) mustInsertSessionRow(t *testing.T, principalID, appID, parentID int64, expires time.Duration) int64 {
	t.Helper()
	id, err := s.insertSessionRow(principalID, appID, parentID, expires)
	if err != nil {
		t.Fatalf("insert session: %v", err)
	}
	return id
}

func parentArg(id int64) pgtype.Int8 { return pgtype.Int8{Int64: id, Valid: true} }
func appArg(id int64) pgtype.Int8    { return pgtype.Int8{Int64: id, Valid: true} }

func wantMF101(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: succeeded, want MF101", what)
	}
	if !svc.IsSessionInvariantError(err) {
		t.Errorf("%s: err = %v, want SQLSTATE MF101", what, err)
	}
}

func pgCode(err error) (code, constraint string) {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code, pe.ConstraintName
	}
	return "", ""
}

func TestDelegationSchema_SessionInvariants(t *testing.T) {
	user := env.principalID(t, env.register(t).Email)
	other := env.principalID(t, env.register(t).Email)
	appA := env.seedApp(t, uniq("dlg-a-"), false)
	appB := env.seedApp(t, uniq("dlg-b-"), false)
	appC := env.seedApp(t, uniq("dlg-c-"), false)

	parent := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)

	t.Run("valid child", func(t *testing.T) {
		id := env.mustInsertSessionRow(t, user, appB, parent, 30*time.Minute)
		// Shortening is allowed; extending past the parent is not.
		env.exec(t, "shorten child expiry", `UPDATE mod_users.sessions SET expires_at = now() + interval '10 minutes' WHERE id = $1`, id)
		_, err := env.pool.Exec(context.Background(),
			`UPDATE mod_users.sessions SET expires_at = now() + interval '2 hours' WHERE id = $1`, id)
		wantMF101(t, "extending a child past its parent", err)
	})

	t.Run("missing parent", func(t *testing.T) {
		_, err := env.insertSessionRow(user, appB, 999999999, time.Minute)
		// The foreign key and the invariant race on a missing row: the BEFORE
		// trigger runs first, so MF101 is what the caller sees.
		wantMF101(t, "child of a missing parent", err)
	})

	t.Run("nested child", func(t *testing.T) {
		child := env.mustInsertSessionRow(t, user, appC, parent, 30*time.Minute)
		_, err := env.insertSessionRow(user, appB, child, 10*time.Minute)
		wantMF101(t, "child of a child", err)
		if err != nil && !strings.Contains(err.Error(), "no nesting") {
			t.Errorf("err = %v, want the no-nesting message", err)
		}
	})

	t.Run("child of an impersonation", func(t *testing.T) {
		acme := env.seedParty(t, "Dlg Acme "+uniq("p"))
		admin := env.newImpAdmin(t, acme)
		m := env.newMember(t, acme)
		imp := env.startImp(t, admin.tok.access(), m.profUUID, "delegation").wantStatus(t, http.StatusCreated).tok(t)
		impID := env.sessionID(t, imp.Session.UUID)
		_, err := env.insertSessionRow(m.userID, appB, impID, time.Minute)
		wantMF101(t, "child of an impersonation", err)
		if err != nil && !strings.Contains(err.Error(), "impersonation") {
			t.Errorf("err = %v, want the impersonation message", err)
		}
	})

	t.Run("child that is itself an impersonation", func(t *testing.T) {
		acme := env.seedParty(t, "Dlg Both "+uniq("p"))
		admin := env.newImpAdmin(t, acme)
		m := env.newMember(t, acme)
		adminSess := env.sessionID(t, admin.tok.Session.UUID)
		hostOfMember := env.mustInsertSessionRow(t, m.userID, appA, 0, time.Hour)
		_, err := env.pool.Exec(context.Background(),
			`INSERT INTO mod_users.sessions (principal_id, app_id, parent_session_id, acr, amr, auth_time, expires_at,
			        impersonator_session_id, impersonated_profile_id, impersonator_profile_id, impersonation_reason)
			 VALUES ($1, $2, $3, 1, ARRAY['pwd'], now(), now() + interval '1 minute', $4, $5, $6, 'both')`,
			m.userID, appB, hostOfMember, adminSess, m.profileID, admin.profileID)
		wantMF101(t, "a row carrying both parent and impersonator", err)
	})

	t.Run("cross-principal child", func(t *testing.T) {
		_, err := env.insertSessionRow(other, appB, parent, time.Minute)
		wantMF101(t, "child of another principal's session", err)
	})

	t.Run("same-app child", func(t *testing.T) {
		_, err := env.insertSessionRow(user, appA, parent, time.Minute)
		wantMF101(t, "child with the parent's app", err)
	})

	t.Run("null app", func(t *testing.T) {
		_, err := env.insertSessionRow(user, 0, parent, time.Minute)
		wantMF101(t, "child with no app", err)
	})

	t.Run("child outliving parent", func(t *testing.T) {
		_, err := env.insertSessionRow(user, appB, parent, 2*time.Hour)
		wantMF101(t, "child outliving its parent", err)
	})

	t.Run("revoked parent", func(t *testing.T) {
		p := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)
		env.exec(t, "revoke parent", `UPDATE mod_users.sessions SET revoked_at = now(), revoke_reason = 'logout' WHERE id = $1`, p)
		_, err := env.insertSessionRow(user, appB, p, 10*time.Minute)
		wantMF101(t, "child of a revoked parent", err)
		if err != nil && !strings.Contains(err.Error(), "revoked or expired") {
			t.Errorf("err = %v, want the revoked-or-expired message", err)
		}
	})

	t.Run("expired parent", func(t *testing.T) {
		p := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)
		env.exec(t, "expire parent", `UPDATE mod_users.sessions SET expires_at = now() - interval '1 second' WHERE id = $1`, p)
		_, err := env.insertSessionRow(user, appB, p, -time.Minute)
		wantMF101(t, "child of an expired parent", err)
		if err != nil && !strings.Contains(err.Error(), "revoked or expired") {
			t.Errorf("err = %v, want the revoked-or-expired message", err)
		}
	})

	t.Run("child acr above parent", func(t *testing.T) {
		// The parent row carries acr 1.
		_, err := env.pool.Exec(context.Background(),
			`INSERT INTO mod_users.sessions (principal_id, app_id, parent_session_id, acr, amr, auth_time, expires_at)
			 VALUES ($1, $2, $3, 2, ARRAY['pwd'], now(), now() + interval '1 minute')`,
			user, appB, parent)
		wantMF101(t, "child with an acr above its parent", err)
		if err != nil && !strings.Contains(err.Error(), "acr") {
			t.Errorf("err = %v, want the acr message", err)
		}
	})

	t.Run("parent change on update", func(t *testing.T) {
		parent2 := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)
		parent := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)
		child := env.mustInsertSessionRow(t, user, appC, parent, 10*time.Minute)
		_, err := env.pool.Exec(context.Background(),
			`UPDATE mod_users.sessions SET parent_session_id = $2 WHERE id = $1`, child, parent2)
		wantMF101(t, "changing parent_session_id", err)
		_, err = env.pool.Exec(context.Background(),
			`UPDATE mod_users.sessions SET parent_session_id = NULL WHERE id = $1`, child)
		wantMF101(t, "clearing parent_session_id", err)
		_, err = env.pool.Exec(context.Background(),
			`UPDATE mod_users.sessions SET parent_session_id = $2 WHERE id = $1`, parent2, parent)
		wantMF101(t, "setting parent_session_id on a host session", err)
	})

	t.Run("parent is restricted from deletion", func(t *testing.T) {
		p := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)
		env.mustInsertSessionRow(t, user, appB, p, 10*time.Minute)
		_, err := env.pool.Exec(context.Background(), `DELETE FROM mod_users.sessions WHERE id = $1`, p)
		if code, _ := pgCode(err); code != "23503" {
			t.Errorf("deleting a parent with a child: err = %v, want a foreign-key violation", err)
		}
	})
}

func TestDelegationSchema_OneLiveChildPerPair(t *testing.T) {
	user := env.principalID(t, env.register(t).Email)
	appA := env.seedApp(t, uniq("dlg-a-"), false)
	appB := env.seedApp(t, uniq("dlg-b-"), false)
	appC := env.seedApp(t, uniq("dlg-c-"), false)
	parent := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)

	first := env.mustInsertSessionRow(t, user, appB, parent, 30*time.Minute)
	_, err := env.insertSessionRow(user, appB, parent, 30*time.Minute)
	if code, name := pgCode(err); code != "23505" || name != "sessions_live_child_per_app_uq" {
		t.Fatalf("second live child: err = %v, want a unique violation of sessions_live_child_per_app_uq", err)
	}
	// A different app for the same parent is a different pair.
	env.mustInsertSessionRow(t, user, appC, parent, 30*time.Minute)

	live, err := env.q.GetLiveChildSession(context.Background(), db.GetLiveChildSessionParams{
		ParentSessionID: parentArg(parent), AppID: appArg(appB)})
	if err != nil || live.ID != first {
		t.Fatalf("GetLiveChildSession = (%d, %v), want %d", live.ID, err, first)
	}
	kids, err := env.q.ListLiveChildSessions(context.Background(), parentArg(parent))
	if err != nil || len(kids) != 2 {
		t.Fatalf("ListLiveChildSessions = %d rows, %v; want 2", len(kids), err)
	}

	// A revoked child frees the pair.
	env.exec(t, "revoke child", `UPDATE mod_users.sessions SET revoked_at = now(), revoke_reason = 'logout' WHERE id = $1`, first)
	second := env.mustInsertSessionRow(t, user, appB, parent, 30*time.Minute)
	if second == first {
		t.Fatal("expected a new child row")
	}
	live, err = env.q.GetLiveChildSession(context.Background(), db.GetLiveChildSessionParams{
		ParentSessionID: parentArg(parent), AppID: appArg(appB)})
	if err != nil || live.ID != second {
		t.Fatalf("GetLiveChildSession after revoke = (%d, %v), want %d", live.ID, err, second)
	}
}

func TestDelegationSchema_ReopenAfterChildExpired(t *testing.T) {
	ctx := context.Background()
	user := env.principalID(t, env.register(t).Email)
	appA := env.seedApp(t, uniq("dlg-a-"), false)
	appB := env.seedApp(t, uniq("dlg-b-"), false)
	parent := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)
	parentRow, err := env.q.GetSessionByID(ctx, parent)
	if err != nil {
		t.Fatalf("GetSessionByID: %v", err)
	}
	create := func() (db.Session, error) {
		return env.q.CreateDelegatedSession(ctx, db.CreateDelegatedSessionParams{
			PrincipalID: user, AppID: appArg(appB), Acr: parentRow.Acr, Amr: parentRow.Amr,
			AuthTime: parentRow.AuthTime, ExpiresAt: parentRow.ExpiresAt, ParentSessionID: parentArg(parent),
		})
	}

	first, err := create()
	if err != nil {
		t.Fatalf("CreateDelegatedSession: %v", err)
	}
	// A live child still holds the pair.
	if _, err := create(); err == nil {
		t.Fatal("a second live child of the pair was created")
	} else if code, name := pgCode(err); code != "23505" || name != "sessions_live_child_per_app_uq" {
		t.Fatalf("second live child: err = %v, want a unique violation of sessions_live_child_per_app_uq", err)
	}

	// The child expires while the parent lives; opening the app again succeeds.
	env.exec(t, "expire child", `UPDATE mod_users.sessions SET expires_at = now() - interval '1 second' WHERE id = $1`, first.ID)
	second, err := create()
	if err != nil {
		t.Fatalf("re-open after the child expired: %v", err)
	}
	if second.ID == first.ID {
		t.Fatal("expected a new child row")
	}
	old, err := env.q.GetSessionByID(ctx, first.ID)
	if err != nil {
		t.Fatalf("GetSessionByID: %v", err)
	}
	if old.RevokedAt == nil || old.RevokeReason.String != "expired" {
		t.Errorf("expired child: revoked_at %v, revoke_reason %q; want revoked with 'expired'", old.RevokedAt, old.RevokeReason.String)
	}
	live, err := env.q.GetLiveChildSession(ctx, db.GetLiveChildSessionParams{ParentSessionID: parentArg(parent), AppID: appArg(appB)})
	if err != nil || live.ID != second.ID {
		t.Fatalf("GetLiveChildSession = (%d, %v), want %d", live.ID, err, second.ID)
	}
}

func TestDelegationSchema_RevokeDelegatedChildren(t *testing.T) {
	ctx := context.Background()
	user := env.principalID(t, env.register(t).Email)
	appA := env.seedApp(t, uniq("dlg-a-"), false)
	appB := env.seedApp(t, uniq("dlg-b-"), false)
	appC := env.seedApp(t, uniq("dlg-c-"), false)
	appD := env.seedApp(t, uniq("dlg-d-"), false)
	p1 := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)
	p2 := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)
	c1 := env.mustInsertSessionRow(t, user, appB, p1, 10*time.Minute)
	c2 := env.mustInsertSessionRow(t, user, appC, p1, 10*time.Minute)
	done := env.mustInsertSessionRow(t, user, appD, p1, 10*time.Minute)
	env.exec(t, "revoke one child", `UPDATE mod_users.sessions SET revoked_at = now(), revoke_reason = 'logout' WHERE id = $1`, done)
	other := env.mustInsertSessionRow(t, user, appB, p2, 10*time.Minute)

	rows, err := env.q.RevokeDelegatedChildren(ctx, db.RevokeDelegatedChildrenParams{
		ParentSessionID: parentArg(p1), RevokeReason: pgtype.Text{String: "parent_revoked", Valid: true}})
	if err != nil {
		t.Fatalf("RevokeDelegatedChildren: %v", err)
	}
	got := map[int64]bool{}
	for _, r := range rows {
		got[r.ID] = true
		if r.RevokeReason.String != "parent_revoked" {
			t.Errorf("child %d: revoke_reason %q, want parent_revoked", r.ID, r.RevokeReason.String)
		}
	}
	if len(rows) != 2 || !got[c1] || !got[c2] {
		t.Errorf("RevokeDelegatedChildren returned %v, want exactly {%d, %d}", got, c1, c2)
	}
	for _, id := range []int64{other, p1, p2} {
		row, err := env.q.GetSessionByID(ctx, id)
		if err != nil || row.RevokedAt != nil {
			t.Errorf("session %d: revoked_at %v, %v; want unrevoked", id, row.RevokedAt, err)
		}
	}
	if row, _ := env.q.GetSessionByID(ctx, done); row.RevokeReason.String != "logout" {
		t.Errorf("an already revoked child was revoked again: revoke_reason %q", row.RevokeReason.String)
	}
}

func TestDelegationSchema_LiveReadsHideChildrenOfDeadParents(t *testing.T) {
	ctx := context.Background()
	user := env.principalID(t, env.register(t).Email)
	appA := env.seedApp(t, uniq("dlg-a-"), false)
	appB := env.seedApp(t, uniq("dlg-b-"), false)
	revokedParent := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)
	expiredParent := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)
	liveParent := env.mustInsertSessionRow(t, user, appA, 0, time.Hour)
	ofRevoked := env.mustInsertSessionRow(t, user, appB, revokedParent, 10*time.Minute)
	ofExpired := env.mustInsertSessionRow(t, user, appB, expiredParent, 10*time.Minute)
	ofLive := env.mustInsertSessionRow(t, user, appB, liveParent, 10*time.Minute)
	env.exec(t, "revoke parent", `UPDATE mod_users.sessions SET revoked_at = now(), revoke_reason = 'logout' WHERE id = $1`, revokedParent)
	env.exec(t, "expire parent", `UPDATE mod_users.sessions SET expires_at = now() - interval '1 second' WHERE id = $1`, expiredParent)

	for _, p := range []int64{revokedParent, expiredParent} {
		if row, err := env.q.GetLiveChildSession(ctx, db.GetLiveChildSessionParams{ParentSessionID: parentArg(p), AppID: appArg(appB)}); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("GetLiveChildSession under dead parent %d = (%d, %v), want no rows", p, row.ID, err)
		}
	}
	if row, err := env.q.GetLiveChildSession(ctx, db.GetLiveChildSessionParams{ParentSessionID: parentArg(liveParent), AppID: appArg(appB)}); err != nil || row.ID != ofLive {
		t.Errorf("GetLiveChildSession under the live parent = (%d, %v), want %d", row.ID, err, ofLive)
	}

	rows, err := env.q.ListLiveSessionsByPrincipal(ctx, user)
	if err != nil {
		t.Fatalf("ListLiveSessionsByPrincipal: %v", err)
	}
	listed := map[int64]bool{}
	for _, r := range rows {
		listed[r.ID] = true
	}
	if listed[ofRevoked] || listed[ofExpired] {
		t.Errorf("ListLiveSessionsByPrincipal lists a child of a dead parent: %v", listed)
	}
	if !listed[ofLive] || !listed[liveParent] {
		t.Errorf("ListLiveSessionsByPrincipal = %v, want the live parent %d and its child %d", listed, liveParent, ofLive)
	}
}

func TestDelegationSchema_OriginCheck(t *testing.T) {
	app := env.seedApp(t, uniq("dlg-o-"), false)
	insert := func(origin string) error {
		_, err := env.pool.Exec(context.Background(),
			`INSERT INTO mod_users.app_client_origins (app_id, origin) VALUES ($1, $2)`, app, origin)
		return err
	}
	for _, ok := range []string{
		"https://app.example.com", "https://app.example.com:8443", "https://localhost",
		"http://localhost", "http://localhost:3000", "http://127.0.0.1:8080",
		"http://app.localhost:3200", "http://localhost:3200", "http://a.b.localhost",
	} {
		if err := insert(ok); err != nil {
			t.Errorf("origin %q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"https://app.example.com/path", "https://app.example.com/", "https://*.example.com",
		"*", "http://app.example.com", "http://localhost/", "https://app.example.com?x=1",
		"https://app.example.com#f", "HTTPS://app.example.com", "https://App.example.com",
		"app.example.com", "ftp://app.example.com", "https://", "http://localhost.evil.com",
		"https://app.example.com\n", "http://evil.example", "http://evil.com.localhost.example",
		"http://app.localhost/", "HTTP://app.localhost:3200", "http://APP.localhost:3200",
		"http://LOCALHOST:3200", "http://127.0.0.1:8080/", "http://-a.localhost", "http://a..localhost",
	} {
		err := insert(bad)
		if code, name := pgCode(err); code != "23514" || name != "app_client_origins_origin_format" {
			t.Errorf("origin %q: err = %v, want the origin CHECK violation", bad, err)
		}
	}
	if err := insert("https://app.example.com"); err == nil {
		t.Error("a repeated (app, origin) was accepted")
	} else if code, name := pgCode(err); code != "23505" || name != "app_client_origins_app_origin_uq" {
		t.Errorf("repeat: err = %v, want a unique violation", err)
	}

	slug := uniq("dlg-s-")
	slugApp := env.seedApp(t, slug, false)
	if _, err := env.q.CreateAppClientOrigin(context.Background(), db.CreateAppClientOriginParams{AppID: slugApp, Origin: "https://x.example.com"}); err != nil {
		t.Fatalf("CreateAppClientOrigin: %v", err)
	}
	if ok, err := env.q.AppClientOriginExists(context.Background(), "https://x.example.com"); err != nil || !ok {
		t.Errorf("AppClientOriginExists = %v, %v", ok, err)
	}
	if row, err := env.q.GetAppClientOriginBySlug(context.Background(), db.GetAppClientOriginBySlugParams{AppSlug: slug, Origin: "https://x.example.com"}); err != nil || row.AppID != slugApp {
		t.Errorf("GetAppClientOriginBySlug = %+v, %v", row, err)
	}
	if _, err := env.q.GetAppClientOriginBySlug(context.Background(), db.GetAppClientOriginBySlugParams{AppSlug: slug, Origin: "https://app.example.com"}); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("another app's origin resolved for the slug: err = %v, want no rows", err)
	}
	if n, err := env.q.DeleteAppClientOrigin(context.Background(), db.DeleteAppClientOriginParams{AppID: slugApp, Origin: "https://x.example.com"}); err != nil || n != 1 {
		t.Errorf("DeleteAppClientOrigin = %d, %v", n, err)
	}
}

func TestDelegationSchema_FactorCopyAndHostCookie(t *testing.T) {
	ctx := context.Background()
	acct := env.register(t)
	user := env.principalID(t, acct.Email)
	parent := env.sessionID(t, acct.tk.Session.UUID)
	appB := env.seedApp(t, uniq("dlg-f-"), false)
	parentRow := env.sessionRow(t, acct.tk.Session.UUID)

	child, err := env.q.CreateDelegatedSession(ctx, db.CreateDelegatedSessionParams{
		PrincipalID: user, AppID: appArg(appB), Acr: parentRow.Acr, Amr: parentRow.Amr,
		AuthTime: parentRow.AuthTime, ExpiresAt: parentRow.ExpiresAt, ParentSessionID: parentArg(parent),
	})
	if err != nil {
		t.Fatalf("CreateDelegatedSession: %v", err)
	}
	copied, err := env.q.CopySessionFactors(ctx, db.CopySessionFactorsParams{ChildSessionID: child.ID, ParentSessionID: parent})
	if err != nil || len(copied) == 0 {
		t.Fatalf("CopySessionFactors = %d rows, %v", len(copied), err)
	}
	// A child of another parent receives nothing from this session's factors.
	otherParent := env.mustInsertSessionRow(t, user, env.seedApp(t, uniq("dlg-g-"), false), 0, time.Hour)
	foreignChild := env.mustInsertSessionRow(t, user, appB, otherParent, 10*time.Minute)
	if rows, err := env.q.CopySessionFactors(ctx, db.CopySessionFactorsParams{ChildSessionID: foreignChild, ParentSessionID: parent}); err != nil || len(rows) != 0 {
		t.Errorf("CopySessionFactors with a mismatched parent = %d rows, %v; want 0", len(rows), err)
	}
	want, _ := env.q.ListSessionFactors(ctx, parent)
	if len(copied) != len(want) {
		t.Fatalf("copied %d factors, parent has %d", len(copied), len(want))
	}
	for i, f := range copied {
		w := want[i].SessionFactor
		if f.CredentialID != w.CredentialID || !f.VerifiedAt.Time.Equal(w.VerifiedAt.Time) {
			t.Errorf("factor %d: copied (%d, %v), parent (%d, %v); verified_at must be copied, not now",
				i, f.CredentialID, f.VerifiedAt, w.CredentialID, w.VerifiedAt)
		}
	}

	// Host cookie digest: only a 32-byte digest, only on a host session. The
	// registration may have issued the session its own reference; start from
	// none.
	if _, err := env.q.DeleteHostSessionCookie(ctx, parent); err != nil {
		t.Fatalf("DeleteHostSessionCookie: %v", err)
	}
	sum := sha256.Sum256([]byte("opaque-cookie-value-" + uniq("c")))
	if _, err := env.q.CreateHostSessionCookie(ctx, db.CreateHostSessionCookieParams{SessionID: parent, CookieHash: sum[:5]}); err == nil {
		t.Error("a short digest was accepted")
	}
	_, err = env.q.CreateHostSessionCookie(ctx, db.CreateHostSessionCookieParams{SessionID: child.ID, CookieHash: sum[:]})
	wantMF101(t, "a cookie digest on a child session", err)
	if _, err := env.q.CreateHostSessionCookie(ctx, db.CreateHostSessionCookieParams{SessionID: parent, CookieHash: sum[:]}); err != nil {
		t.Fatalf("CreateHostSessionCookie: %v", err)
	}
	other := sha256.Sum256([]byte("another"))
	if _, err := env.q.CreateHostSessionCookie(ctx, db.CreateHostSessionCookieParams{SessionID: parent, CookieHash: other[:]}); err == nil {
		t.Error("a second cookie digest for one host session was accepted")
	}
	got, err := env.q.GetLiveSessionByHostCookieHash(ctx, sum[:])
	if err != nil || got.ID != parent {
		t.Fatalf("GetLiveSessionByHostCookieHash = (%d, %v), want %d", got.ID, err, parent)
	}
	if _, err := env.q.GetLiveSessionByHostCookieHash(ctx, other[:]); err == nil {
		t.Error("an unknown digest resolved a session")
	}
	// Revocation of the session ends resolution.
	env.exec(t, "revoke host session", `UPDATE mod_users.sessions SET revoked_at = now(), revoke_reason = 'logout' WHERE id = $1`, parent)
	if _, err := env.q.GetLiveSessionByHostCookieHash(ctx, sum[:]); err == nil {
		t.Error("a revoked session still resolved through its cookie digest")
	}
	if n, err := env.q.DeleteHostSessionCookie(ctx, parent); err != nil || n != 1 {
		t.Errorf("DeleteHostSessionCookie = %d, %v", n, err)
	}
}
