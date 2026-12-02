//go:build integration

package integration

// A client app in remote host mode needs no access to mod_users.oidc_config
// or mod_users.oidc_providers. Its OIDC boot state is the confirmed opt-out
// without a database read, so refreshing it succeeds under a login role that
// holds EXECUTE on the three session and gate entry points and no SELECT on
// any mod_users table.
//
//	remote-mode refresh under a role with no mod_users table grant   TestRemoteBoot_NoOIDCTableAccess

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/moduleforge/mod-users/api/internal/auth"
	"github.com/moduleforge/mod-users/api/internal/config"
	"github.com/moduleforge/mod-users/api/internal/handlers"
	db "github.com/moduleforge/mod-users/model/db"
)

// newNoTableGrantPool creates a login role holding USAGE on mod_users and
// EXECUTE on definerEntryPoints and no SELECT on any mod_users table, and
// returns a pool connected as it. The role is removed when the test ends.
func newNoTableGrantPool(t *testing.T) *pgxpool.Pool {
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
	}
	for _, fn := range definerEntryPoints {
		// fn is a fixed signature from definerEntryPoints, never input.
		stmts = append(stmts, fmt.Sprintf(`GRANT EXECUTE ON FUNCTION %s TO %s`, fn, ident))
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

	dsn := fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=disable", role, password, resolveHost(), resolvePort(), integDB)
	pool, err := pgxpool.New(ctx, dsn)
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

func TestRemoteBoot_NoOIDCTableAccess(t *testing.T) {
	ctx := context.Background()
	role := newNoTableGrantPool(t)

	for _, tbl := range []string{"oidc_config", "oidc_providers"} {
		var n int64
		err := role.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM mod_users.%s`, pgx.Identifier{tbl}.Sanitize())).Scan(&n)
		if code, _ := pgCode(err); code != "42501" {
			t.Fatalf("SELECT on mod_users.%s: err = %v, want 42501", tbl, err)
		}
	}

	cfg := clientAppConfig(t, uniq("remote-boot-"))
	oauth, err := auth.NewOAuth(ctx, cfg)
	if err != nil {
		t.Fatalf("oauth: %v", err)
	}
	h := handlers.NewOIDCConfigHandler(handlers.OIDCConfigDeps{
		Queries:      db.New(role),
		OAuth:        oauth,
		EnvRegistry:  cfg.Providers,
		TokenDisplay: config.TokenDisplayStderr,
		Remote:       cfg.Auth.RemoteHost(),
	})
	if !h.IsRemoteHost() {
		t.Fatal("the handler is not a client app")
	}
	if err := h.RefreshState(ctx); err != nil {
		t.Fatalf("RefreshState under a role with no oidc_config or oidc_providers grant: %v", err)
	}
	if got := h.CurrentState(); got != config.BootStateConfirmedOptOut {
		t.Errorf("CurrentState = %v, want %v", got, config.BootStateConfirmedOptOut)
	}
	if err := h.ApplyDBOverridesToOAuth(ctx); err != nil {
		t.Errorf("ApplyDBOverridesToOAuth under the role: %v", err)
	}
}
