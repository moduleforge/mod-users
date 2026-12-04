//go:build integration

package integration

// The SQL entry points a managed app's database role reaches with a session
// token, run as a restricted login role shaped like such an app: it reads the
// user, credential and policy tables and every public table, but no session
// table, and writes nothing in mod_users. session_liveness and
// owning_party_gate are SECURITY DEFINER, so liveness (including a delegated
// child's parent clause), the Authenticator's liveness query and the
// owning-party gate (directly and through access_row_permitted) evaluate for
// it, while a direct read of mod_users.sessions is refused. The baseline
// revokes EXECUTE on every DEFINER function (the credential_safe_details
// projection included) from PUBLIC, so the role reaches them only through an
// explicit grant, and a role with USAGE on mod_users but no such grant is
// refused.
//
//	restricted role: liveness, gate, row filter, parent revoked/expired   TestDefinerLiveness_RestrictedAppRole
//	gate refuses a session whose principal does not hold the profile       TestDefinerLiveness_RestrictedAppRole
//	gate refuses another principal's credential for the profile            TestDefinerLiveness_RestrictedAppRole
//	gate refuses a revoked or expired session, or a child of an ended parent TestDefinerLiveness_RestrictedAppRole
//	gate answers an impersonation only for its impersonated profile        TestDefinerLiveness_RestrictedAppRole
//	USAGE without EXECUTE is refused on every DEFINER function            TestDefinerLiveness_NoExecuteRefused

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/moduleforge/mod-users/api/internal/auth"
	"github.com/moduleforge/mod-users/api/internal/config"
)

// clientAppAuthConfig is the authentication configuration of clientAppConfig.
func clientAppAuthConfig(t *testing.T, slug string) config.AuthConfig {
	t.Helper()
	return clientAppConfig(t, slug).Auth
}

// clientAppConfig loads, through config.Load, the configuration of a client
// app (remote host mode) whose own slug is slug and which verifies the
// stack's tokens with the stack's public key and holds no signing key: the
// configuration a managed app runs with. Its audience policy is the pinned own
// audience, decided without the client-origin registry, which the app's role
// cannot read.
func clientAppConfig(t *testing.T, slug string) *config.Config {
	t.Helper()
	return clientAppConfigFor(t, slug, "https://host.example.com")
}

// clientAppConfigFor is clientAppConfig for a client app whose authorization
// host is the origin hostURL.
func clientAppConfigFor(t *testing.T, slug, hostURL string) *config.Config {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(env.signKey.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatalf("marshal public key: %v", err)
	}
	for k, v := range map[string]string{
		"AUTH_HOST_URL":           hostURL,
		"AUTH_DEFAULT_AUDIENCE":   slug,
		"AUTH_ACCEPTED_AUDIENCES": slug,
		"JWT_SIGNING_KEY":         "",
		"JWT_VERIFY_PUBLIC_KEYS":  string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})),
		"LOCAL_ISSUER":            integIssuer,
		"DEPLOY_MODE":             "k8s",
		"DB_URL":                  "postgres://user:pass@127.0.0.1:1/users",
		"MFAPP_DATABASE_URL":      "",
		"AUTH_PROVIDERS":          "",
	} {
		t.Setenv(k, v)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load client app configuration: %v", err)
	}
	if cfg.Auth.RemoteHost() == nil {
		t.Fatal("the client app configuration is not in remote host mode")
	}
	return cfg
}

// appRoleTables are the mod_users tables a managed app's role may read: the
// verified minimal set a client app's whole mounted surface needs (see
// TestClientAppTableReads_MinimalSet). It holds no grant on either OIDC table
// (a client app's OIDC boot state needs no database read, so no client
// secret), app_client_origins (a client app decides its audience
// without the client-origin registry), any session table, auth_challenges or
// auth_signing_keys, and none of cred_password, cred_ssh_key and cred_api_key
// (the credential lists read their safe columns through
// mod_users.credential_safe_details).
var appRoleTables = []string{
	"users", "user_identifiers", "credential_kinds", "credentials", "cred_oidc",
	"party_authn_policies", "credential_party_authorizations",
}

// definerEntryPoints are the mod_users functions a composing host grants
// EXECUTE on to an application role: the three SECURITY DEFINER functions and
// the INVOKER wrapper that calls the gate.
var definerEntryPoints = []string{
	"mod_users.session_liveness(UUID, UUID, UUID)",
	"mod_users.owning_party_gate(BIGINT, BIGINT, BIGINT, BIGINT, BIGINT)",
	"mod_users.access_row_permitted(BIGINT, BIGINT, BIGINT, BIGINT, BIGINT, BOOLEAN)",
	credentialSafeDetailsFn,
}

// credentialSafeDetailsFn is the SECURITY DEFINER projection the credential
// list routes read the per-kind safe columns through.
const credentialSafeDetailsFn = "mod_users.credential_safe_details(BIGINT)"

// restrictedGrants is the privilege set of a restricted managed-app role: the
// mod_users tables it may SELECT and the functions it may EXECUTE. Every
// restricted role also holds USAGE on mod_users and public, SELECT on every
// public table and EXECUTE on the public functions.
type restrictedGrants struct {
	tables []string
	execs  []string
}

// managedAppGrants is the verified managed-app grant set: appRoleTables plus
// EXECUTE on definerEntryPoints.
func managedAppGrants() restrictedGrants {
	return restrictedGrants{tables: appRoleTables, execs: definerEntryPoints}
}

// newRestrictedAppPool creates a login role shaped like a managed app and
// returns a pool connected as it. With grantExecute the role receives
// EXECUTE on definerEntryPoints explicitly, as a composing host grants it;
// without it the role holds USAGE on mod_users and no EXECUTE grant at all.
// The role and its privileges are removed when the test ends.
func newRestrictedAppPool(t *testing.T, grantExecute bool) *pgxpool.Pool {
	t.Helper()
	return newRestrictedAppPoolTraced(t, grantExecute, nil)
}

// newRestrictedAppPoolTraced is newRestrictedAppPool with tracer, when not
// nil, observing every statement the pool runs.
func newRestrictedAppPoolTraced(t *testing.T, grantExecute bool, tracer pgx.QueryTracer) *pgxpool.Pool {
	t.Helper()
	g := managedAppGrants()
	if !grantExecute {
		g.execs = nil
	}
	return newRestrictedAppPoolGrants(t, g, grantExecute, tracer)
}

// newRestrictedAppPoolGrants is newRestrictedAppPoolTraced with an explicit
// privilege set. publicFuncs also grants EXECUTE on the public functions. The
// pool's search_path is mod_mfmanager, public, as a managed app's: mod_users is
// never on it, so every mod_users reference must be schema-qualified.
func newRestrictedAppPoolGrants(t *testing.T, g restrictedGrants, publicFuncs bool, tracer pgx.QueryTracer) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	suffix := make([]byte, 8)
	secret := make([]byte, 16)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatalf("role suffix: %v", err)
	}
	if _, err := rand.Read(secret); err != nil {
		t.Fatalf("role secret: %v", err)
	}
	role := "mf_app_" + hex.EncodeToString(suffix)
	password := hex.EncodeToString(secret)
	ident := pgx.Identifier{role}.Sanitize()

	// Role names and passwords cannot be bound parameters; both are generated
	// here from hex digits only.
	stmts := []string{
		fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT`, ident, password),
		fmt.Sprintf(`GRANT USAGE ON SCHEMA mod_users, public TO %s`, ident),
		fmt.Sprintf(`GRANT SELECT ON ALL TABLES IN SCHEMA public TO %s`, ident),
	}
	if publicFuncs {
		stmts = append(stmts, fmt.Sprintf(`GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA public TO %s`, ident))
	}
	for _, fn := range g.execs {
		// fn is a fixed signature from definerEntryPoints, never input.
		stmts = append(stmts, fmt.Sprintf(`GRANT EXECUTE ON FUNCTION %s TO %s`, fn, ident))
	}
	for _, tbl := range g.tables {
		stmts = append(stmts, fmt.Sprintf(`GRANT SELECT ON mod_users.%s TO %s`, pgx.Identifier{tbl}.Sanitize(), ident))
	}
	t.Cleanup(func() {
		for _, s := range []string{
			fmt.Sprintf(`DROP OWNED BY %s`, ident),
			fmt.Sprintf(`DROP ROLE IF EXISTS %s`, ident),
		} {
			if _, err := env.pool.Exec(context.Background(), s); err != nil {
				t.Errorf("drop restricted role: %v", err)
			}
		}
	})
	for _, s := range stmts {
		if _, err := env.pool.Exec(ctx, s); err != nil {
			t.Fatalf("create restricted role: %v", err)
		}
	}

	dsn := fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=disable&options=-c%%20search_path%%3Dmod_mfmanager%%2Cpublic",
		role, password, resolveHost(), resolvePort(), integDB)
	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse restricted pool DSN: %v", err)
	}
	if tracer != nil {
		poolCfg.ConnConfig.Tracer = tracer
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		t.Fatalf("open restricted pool: %v", err)
	}
	// Registered after the role cleanup, so it runs first: the role cannot be
	// dropped while a connection uses it.
	t.Cleanup(pool.Close)
	var current string
	if err := pool.QueryRow(ctx, `SELECT current_user`).Scan(&current); err != nil {
		t.Fatalf("connect as restricted role: %v", err)
	}
	if current != role {
		t.Fatalf("current_user = %q, want %q", current, role)
	}
	return pool
}

// delegatedPair inserts, as the owner, a host session of user (no app) with
// the credential as its factor, and a delegated child for app with the
// factor copied. It returns both ids and the child's uuid.
func delegatedPair(t *testing.T, user, app, credential int64) (parent, child int64, childUUID string) {
	t.Helper()
	parent = env.mustInsertSessionRow(t, user, 0, 0, time.Hour)
	env.exec(t, "parent factor",
		`INSERT INTO mod_users.session_factors (session_id, credential_id) VALUES ($1, $2)`, parent, credential)
	child = env.mustInsertSessionRow(t, user, app, parent, 30*time.Minute)
	env.exec(t, "copy factors",
		`INSERT INTO mod_users.session_factors (session_id, credential_id, asserted_acr)
		 SELECT $1, f.credential_id, f.asserted_acr FROM mod_users.session_factors f WHERE f.session_id = $2`,
		child, parent)
	if err := env.pool.QueryRow(context.Background(),
		`SELECT uuid::text FROM mod_users.sessions WHERE id = $1`, child).Scan(&childUUID); err != nil {
		t.Fatalf("child uuid: %v", err)
	}
	return parent, child, childUUID
}

func TestDefinerLiveness_RestrictedAppRole(t *testing.T) {
	ctx := context.Background()
	user := env.principalID(t, env.register(t).Email)
	profile := env.personalProfileID(t, user)
	cred := env.scanInt64(t, "password credential",
		`SELECT id FROM mod_users.credentials WHERE principal_id = $1 AND kind = 'password'`, user)
	appSlug := uniq("definer-app-")
	app := env.seedApp(t, appSlug, false)
	userUUID := env.entityUUID(t, user)
	profileUUID := env.profileUUID(t, profile)

	// Owner-side policy fixtures: a party whose 'authorized' rule the
	// credential meets, one whose 'authorized' rule it does not, and one
	// whose min_acr the session's acr (1) does not reach.
	authorizedParty := env.seedParty(t, uniq("definer-ok-"))
	unauthorizedParty := env.seedParty(t, uniq("definer-auth-"))
	acrParty := env.seedParty(t, uniq("definer-acr-"))
	for _, p := range []struct {
		party  int64
		rule   string
		minACR int
	}{{authorizedParty, "authorized", 1}, {unauthorizedParty, "authorized", 1}, {acrParty, "any", 2}} {
		env.exec(t, "party policy",
			`INSERT INTO mod_users.party_authn_policies (party_id, credential_rule, min_acr) VALUES ($1, $2, $3)`,
			p.party, p.rule, p.minACR)
	}
	env.exec(t, "authorize credential",
		`INSERT INTO mod_users.credential_party_authorizations (credential_id, party_id, authorized_by_profile_id)
		 VALUES ($1, $2, $3)`, cred, authorizedParty, profile)
	partyOwnedEntity := env.entityOf(t, env.pool, "organization", &authorizedParty)
	restrictedOwnedEntity := env.entityOf(t, env.pool, "organization", &unauthorizedParty)

	parent, child, childUUID := delegatedPair(t, user, app, cred)

	app1 := newRestrictedAppPool(t, true)

	// A second user's profile: the session above belongs to user, whose
	// principal does not hold it. The second user's password credential is
	// authorized for authorizedParty too, so the gate can refuse it for
	// user's profile only on the holder check.
	otherUser := env.principalID(t, env.register(t).Email)
	otherProfile := env.personalProfileID(t, otherUser)
	otherCred := env.scanInt64(t, "second password credential",
		`SELECT id FROM mod_users.credentials WHERE principal_id = $1 AND kind = 'password'`, otherUser)
	env.exec(t, "authorize second credential",
		`INSERT INTO mod_users.credential_party_authorizations (credential_id, party_id, authorized_by_profile_id)
		 VALUES ($1, $2, $3)`, otherCred, authorizedParty, otherProfile)

	// gateFor runs owning_party_gate as the app role for profile p with
	// session s (0 for none) or credential c (0 for none), gated by owner only.
	gateFor := func(t *testing.T, p, s, c, owner int64) bool {
		t.Helper()
		var ok bool
		if err := app1.QueryRow(ctx,
			`SELECT mod_users.owning_party_gate($1::bigint, $2::bigint, $3::bigint, NULL, $4::bigint)`,
			p, s, c, owner).Scan(&ok); err != nil {
			t.Fatalf("owning_party_gate as the app role: %v", err)
		}
		return ok
	}
	// sessionWithFactor inserts, as the owner, a host session of principal
	// with credential as its factor.
	sessionWithFactor := func(t *testing.T, principal, credential int64) int64 {
		t.Helper()
		id := env.mustInsertSessionRow(t, principal, 0, 0, time.Hour)
		env.exec(t, "session factor",
			`INSERT INTO mod_users.session_factors (session_id, credential_id) VALUES ($1, $2)`, id, credential)
		return id
	}

	liveness := func(t *testing.T, sessionUUID string) (status string, impersonator *int64) {
		t.Helper()
		if err := app1.QueryRow(ctx,
			`SELECT status, impersonator_principal_id FROM mod_users.session_liveness($1::uuid, $2::uuid, $3::uuid)`,
			sessionUUID, userUUID, profileUUID).Scan(&status, &impersonator); err != nil {
			t.Fatalf("session_liveness as the app role: %v", err)
		}
		return status, impersonator
	}

	authn := func(t *testing.T) *auth.Authenticator {
		t.Helper()
		verifier, err := auth.NewLocalVerifier(ctx, env.cfg.LocalAuth)
		if err != nil {
			t.Fatalf("verifier: %v", err)
		}
		return auth.NewAuthenticator(app1, verifier, clientAppAuthConfig(t, appSlug))
	}(t)
	childToken := func(t *testing.T, sessionUUID string) string {
		t.Helper()
		tok, _, err := auth.IssueSessionToken(env.signer, auth.SessionTokenParams{
			Issuer: integIssuer, Audience: appSlug,
			PrincipalUUID: mustUUID(t, userUUID), SessionUUID: mustUUID(t, sessionUUID),
			ProfileUUID: mustUUID(t, profileUUID), ACR: 1, AMR: []string{"pwd"},
			AuthTime: time.Now(), TTL: 5 * time.Minute, SessionExpiresAt: time.Now().Add(30 * time.Minute),
		}, time.Now())
		if err != nil {
			t.Fatalf("issue child token: %v", err)
		}
		return tok
	}
	authenticate := func(tok string) error {
		r := httptest.NewRequest("GET", "/v1/x", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		_, err := authn.Authenticate(r)
		return err
	}

	t.Run("session tables are unreadable", func(t *testing.T) {
		for _, tbl := range []string{"sessions", "session_factors", "session_refresh_tokens", "auth_challenges"} {
			var n int64
			err := app1.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM mod_users.%s`, pgx.Identifier{tbl}.Sanitize())).Scan(&n)
			if code, _ := pgCode(err); code != "42501" {
				t.Errorf("SELECT on mod_users.%s: err = %v, want SQLSTATE 42501", tbl, err)
			}
		}
		if _, err := app1.Exec(ctx, `UPDATE mod_users.users SET is_guest = is_guest WHERE false`); err == nil {
			t.Error("UPDATE on mod_users.users succeeded for the app role")
		} else if code, _ := pgCode(err); code != "42501" {
			t.Errorf("UPDATE on mod_users.users: err = %v, want SQLSTATE 42501", err)
		}
	})

	t.Run("live delegated child", func(t *testing.T) {
		status, impersonator := liveness(t, childUUID)
		if status != "ok" {
			t.Fatalf("child liveness = %q, want ok", status)
		}
		if impersonator != nil {
			t.Errorf("impersonator_principal_id = %d, want NULL for a delegated child", *impersonator)
		}
		if unknown, _ := liveness(t, "00000000-0000-0000-0000-000000000000"); unknown != "session_revoked" {
			t.Errorf("unknown session liveness = %q, want session_revoked", unknown)
		}
		if err := authenticate(childToken(t, childUUID)); err != nil {
			t.Errorf("Authenticate as the app role: %v", err)
		}
	})

	t.Run("owning-party gate and row filter evaluate", func(t *testing.T) {
		gate := func(entity, owner *int64) bool {
			t.Helper()
			var ok bool
			if err := app1.QueryRow(ctx,
				`SELECT mod_users.owning_party_gate($1::bigint, $2::bigint, 0, $3::bigint, $4::bigint)`,
				profile, child, entity, owner).Scan(&ok); err != nil {
				t.Fatalf("owning_party_gate as the app role: %v", err)
			}
			return ok
		}
		row := func(entity, owner int64) bool {
			t.Helper()
			var ok bool
			if err := app1.QueryRow(ctx,
				`SELECT mod_users.access_row_permitted($1::bigint, $2::bigint, $3::bigint, $4::bigint, 0, false)`,
				profile, entity, owner, child).Scan(&ok); err != nil {
				t.Fatalf("access_row_permitted as the app role: %v", err)
			}
			return ok
		}
		if !gate(nil, nil) {
			t.Error("gate with no owner = false, want true")
		}
		if !gate(nil, &authorizedParty) {
			t.Error("gate for a restrictive party the session's factor is authorized for = false, want true")
		}
		if gate(nil, &unauthorizedParty) {
			t.Error("gate for a restrictive party the factor is not authorized for = true, want false")
		}
		if gate(nil, &acrParty) {
			t.Error("gate for a party whose min_acr the session misses = true, want false")
		}
		if gate(&unauthorizedParty, nil) {
			t.Error("gate on a restrictive party's own row = true, want false")
		}
		if !row(partyOwnedEntity, authorizedParty) {
			t.Error("row filter for a row of the authorized party = false, want true")
		}
		if row(restrictedOwnedEntity, unauthorizedParty) {
			t.Error("row filter for a row of the restrictive party = true, want false")
		}
	})

	t.Run("gate refuses a session the profile's holder does not own", func(t *testing.T) {
		var ok bool
		if err := app1.QueryRow(ctx,
			`SELECT mod_users.owning_party_gate($1::bigint, $2::bigint, 0, NULL, $3::bigint)`,
			otherProfile, child, authorizedParty).Scan(&ok); err != nil {
			t.Fatalf("owning_party_gate as the app role: %v", err)
		}
		if ok {
			t.Error("gate for another holder's profile with this session = true, want false")
		}
		if err := app1.QueryRow(ctx,
			`SELECT mod_users.access_row_permitted($1::bigint, $2::bigint, $3::bigint, $4::bigint, 0, false)`,
			otherProfile, partyOwnedEntity, authorizedParty, child).Scan(&ok); err != nil {
			t.Fatalf("access_row_permitted as the app role: %v", err)
		}
		if ok {
			t.Error("row filter for another holder's profile with this session = true, want false")
		}
	})

	t.Run("gate binds a credential to the profile's holder", func(t *testing.T) {
		if !gateFor(t, profile, 0, cred, authorizedParty) {
			t.Error("gate with the holder's own authorized credential = false, want true")
		}
		if gateFor(t, profile, 0, otherCred, authorizedParty) {
			t.Error("gate with another principal's authorized credential = true, want false")
		}
		if !gateFor(t, otherProfile, 0, otherCred, authorizedParty) {
			t.Error("gate with the second holder's own authorized credential = false, want true")
		}
	})

	t.Run("gate refuses a revoked or expired credential", func(t *testing.T) {
		// Credentials created for this subtest only, so the shared cred and
		// otherCred stay live for the later subtests.
		newCred := func(label string) int64 {
			t.Helper()
			id := env.scanInt64(t, label,
				`INSERT INTO mod_users.credentials (principal_id, kind) VALUES ($1, 'password') RETURNING id`, user)
			env.exec(t, "authorize "+label,
				`INSERT INTO mod_users.credential_party_authorizations (credential_id, party_id, authorized_by_profile_id)
				 VALUES ($1, $2, $3)`, id, authorizedParty, profile)
			return id
		}

		expiring := newCred("expiring credential")
		if !gateFor(t, profile, 0, expiring, authorizedParty) {
			t.Fatal("gate with a live authorized credential = false, want true")
		}
		env.exec(t, "expire credential",
			`UPDATE mod_users.credentials SET expires_at = now() - interval '1 second' WHERE id = $1`, expiring)
		if gateFor(t, profile, 0, expiring, authorizedParty) {
			t.Error("gate with an expired credential of the holder = true, want false")
		}

		revoking := newCred("revoking credential")
		if !gateFor(t, profile, 0, revoking, authorizedParty) {
			t.Fatal("gate with a live authorized credential = false, want true")
		}
		env.exec(t, "revoke credential",
			`UPDATE mod_users.credentials SET revoked_at = now(), revoke_reason = 'user' WHERE id = $1`, revoking)
		if gateFor(t, profile, 0, revoking, authorizedParty) {
			t.Error("gate with a revoked credential of the holder = true, want false")
		}
	})

	t.Run("gate refuses a session that is not live", func(t *testing.T) {
		live := sessionWithFactor(t, user, cred)
		if !gateFor(t, profile, live, 0, authorizedParty) {
			t.Fatal("gate with a live qualifying session = false, want true")
		}

		revoked := sessionWithFactor(t, user, cred)
		env.exec(t, "revoke session",
			`UPDATE mod_users.sessions SET revoked_at = now(), revoke_reason = 'logout' WHERE id = $1`, revoked)
		if gateFor(t, profile, revoked, 0, authorizedParty) {
			t.Error("gate with a revoked session of the holder = true, want false")
		}

		expired := sessionWithFactor(t, user, cred)
		env.exec(t, "expire session",
			`UPDATE mod_users.sessions SET expires_at = now() - interval '1 second' WHERE id = $1`, expired)
		if gateFor(t, profile, expired, 0, authorizedParty) {
			t.Error("gate with an expired session of the holder = true, want false")
		}
	})

	t.Run("gate answers an impersonation only for its impersonated profile", func(t *testing.T) {
		// user also holds a profile in a party with no policy; an
		// impersonation of that profile by the second user's live session,
		// whose factor is authorized for authorizedParty.
		sideParty := env.seedParty(t, uniq("definer-side-"))
		sideProfile, _ := env.seedPartyProfile(t, user, sideParty, "active")
		adminSess := sessionWithFactor(t, otherUser, otherCred)
		imp := env.scanInt64(t, "impersonation session",
			`INSERT INTO mod_users.sessions (principal_id, acr, amr, auth_time, expires_at,
			        impersonator_session_id, impersonated_profile_id, impersonator_profile_id, impersonation_reason)
			 VALUES ($1, 1, ARRAY['pwd'], now(), now() + interval '10 minutes', $2, $3, $4, 'definer gate')
			 RETURNING id`,
			user, adminSess, sideProfile, otherProfile)

		if !gateFor(t, sideProfile, imp, 0, authorizedParty) {
			t.Fatal("gate for the impersonated profile = false, want true")
		}
		if gateFor(t, profile, imp, 0, authorizedParty) {
			t.Error("gate for another profile of the impersonated holder = true, want false")
		}

		env.exec(t, "revoke impersonator session",
			`UPDATE mod_users.sessions SET revoked_at = now(), revoke_reason = 'logout' WHERE id = $1`, adminSess)
		if gateFor(t, sideProfile, imp, 0, authorizedParty) {
			t.Error("gate for an impersonation whose impersonator session is revoked = true, want false")
		}
	})

	t.Run("revoked parent ends the child", func(t *testing.T) {
		env.exec(t, "revoke parent",
			`UPDATE mod_users.sessions SET revoked_at = now(), revoke_reason = 'logout' WHERE id = $1`, parent)
		if status, _ := liveness(t, childUUID); status != "parent_session_ended" {
			t.Errorf("child liveness after parent revocation = %q, want parent_session_ended", status)
		}
		if gateFor(t, profile, child, 0, authorizedParty) {
			t.Error("gate with a delegated child of a revoked parent = true, want false")
		}
		tok := childToken(t, childUUID)
		err := authenticate(tok)
		var nl *auth.NotLiveError
		if !errors.As(err, &nl) || nl.Status != "parent_session_ended" || nl.Code() != auth.CodeSessionRevoked {
			t.Fatalf("Authenticate = %v, want NotLiveError parent_session_ended (%s)", err, auth.CodeSessionRevoked)
		}
		if strings.Contains(err.Error(), tok) || strings.Contains(err.Error(), childUUID) {
			t.Error("liveness error carries token content")
		}
	})

	t.Run("expired parent ends the child", func(t *testing.T) {
		parent2, child2, child2UUID := delegatedPair(t, user, app, cred)
		if status, _ := liveness(t, child2UUID); status != "ok" {
			t.Fatalf("second child liveness = %q, want ok", status)
		}
		if !gateFor(t, profile, child2, 0, authorizedParty) {
			t.Fatal("gate with a live delegated child = false, want true")
		}
		env.exec(t, "expire parent",
			`UPDATE mod_users.sessions SET expires_at = now() - interval '1 second' WHERE id = $1`, parent2)
		if status, _ := liveness(t, child2UUID); status != "parent_session_ended" {
			t.Errorf("child liveness after parent expiry = %q, want parent_session_ended", status)
		}
		if gateFor(t, profile, child2, 0, authorizedParty) {
			t.Error("gate with a delegated child of an expired parent = true, want false")
		}
	})
}

func TestDefinerLiveness_NoExecuteRefused(t *testing.T) {
	ctx := context.Background()
	app := newRestrictedAppPool(t, false)

	for _, q := range []struct {
		name, sql string
	}{
		{"session_liveness", `SELECT status FROM mod_users.session_liveness(gen_random_uuid(), gen_random_uuid(), gen_random_uuid())`},
		{"owning_party_gate", `SELECT mod_users.owning_party_gate(1, 1, 0, NULL, 1)::text`},
		{"access_row_permitted", `SELECT mod_users.access_row_permitted(1, 1, 1, 1, 0, false)::text`},
		{"credential_safe_details", `SELECT mod_users.credential_safe_details(1)::text`},
	} {
		var out *string
		err := app.QueryRow(ctx, q.sql).Scan(&out)
		if code, _ := pgCode(err); code != "42501" {
			t.Errorf("%s without EXECUTE: err = %v, want SQLSTATE 42501", q.name, err)
		}
	}
}
