//go:build integration

package integration

// Delegated child sessions, registered client origins and host-cookie digests
// at the schema level: sessions are inserted directly so each database
// invariant is exercised on its own.
//
//	child invariants raise MF101                    TestDelegationSchema_SessionInvariants
//	one live child per (parent, app)                TestDelegationSchema_OneLiveChildPerPair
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
		"https://app.example.com\n",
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

	// Host cookie digest: only a 32-byte digest, only on a host session.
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
