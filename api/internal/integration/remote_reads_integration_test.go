//go:build integration

package integration

// A client app (AUTH_HOST_URL set) mounts only the read routes of the
// principals, parties and profiles registrars, and serves them over a pool
// connected as the restricted managed-app role: no session-table read and no
// mod_users write. The host-only writes are not mounted, so they answer 404
// (405 where a mounted read shares the path) instead of failing with a
// database permission error. Each case calls the client app with a
// client-audience child token obtained through authorize and handoff at the
// host.
//
//	route                                                      case
//	GET /v1/principals                                         list answers 200, non-empty
//	GET /v1/principals/{uuid}                                  read answers 200
//	GET /v1/principals/{uuid}/credentials                      list answers 200, non-empty
//	GET /v1/parties/{party_uuid}/profiles                      list answers 200, non-empty
//	GET /v1/parties/{party_uuid}/authn-policy                  read answers 200
//	GET /v1/parties/{party_uuid}/credential-authorizations     list answers 200, non-empty
//	every host-only write                                      404 (405 on a path whose read is mounted), never 500
//
// The restricted role of newClientApp holds SELECT on every public table, the
// mod_users tables in appRoleTables (the managed-app grant set plus
// oidc_config) and EXECUTE on the definer entry points. The principal
// credentials list also selects cred_password, cred_ssh_key and cred_api_key,
// which the managed-app grant set does not include; the test grants the role
// those three SELECTs (remoteReadExtraTables).

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// remoteReadExtraTables are the mod_users tables the mounted reads select
// beyond the managed-app grant set.
var remoteReadExtraTables = []string{"cred_password", "cred_ssh_key", "cred_api_key"}

func TestRemoteReads_RestrictedRole(t *testing.T) {
	host := newHostInstance(t)
	app := newClientApp(t, host.url())

	// The principal credentials list reads the credential-kind tables beyond
	// the managed-app grant set; the role gets exactly those SELECTs here.
	var role string
	if err := app.st.pool.QueryRow(context.Background(), `SELECT current_user`).Scan(&role); err != nil {
		t.Fatalf("restricted role: %v", err)
	}
	for _, tbl := range remoteReadExtraTables {
		env.exec(t, "grant "+tbl, fmt.Sprintf(`GRANT SELECT ON mod_users.%s TO %s`, pgx.Identifier{tbl}.Sanitize(), pgx.Identifier{role}.Sanitize()))
	}

	// The reader administers a party (an owned-scope manage grant on it), so
	// every read below is permitted; the refusal under test is the router's and
	// the database's, not the authorization layer's. The party holds a managed
	// user with a password credential, a profile, an authentication policy and
	// an authorized credential.
	g := env.newGateParty(t)
	rdr := env.registerVerified(t)
	rdrTok, rdrProfile := env.makeOwnedAdmin(t, rdr, g.id)
	env.grantLogin(t, rdrProfile, app.id)
	managedEmail := uniq("managed") + "@example.test"
	managedID := env.seedManagedUser(t, g.id, managedEmail, "managed-password-1")
	env.seedPartyProfile(t, managedID, g.id, "active")
	env.setPolicy(t, g, map[string]any{"credential_rule": "any"}).wantStatus(t, http.StatusOK)
	credUUID := env.credentialUUID(t, env.login(t, account{Email: managedEmail, Password: "managed-password-1"}).access(), "password")
	env.do(t, http.MethodPut, g.path("/credential-authorizations/"+credUUID), g.adminTok.access(), nil).wantStatus(t, http.StatusOK)

	_, code, _ := host.call(t, http.MethodPost, "/v1/session/authorize", rdrTok.access(), authorizeReq(app.slug, "s"), sameOrigin).redirect(t)
	child := host.call(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code), clientSPA(app.url())).wantStatus(t, http.StatusOK).tok(t)

	userUUID := env.entityUUID(t, managedID)
	tok := child.access()

	reads := []struct {
		name, path string
		nonEmpty   bool
	}{
		{"principals list", "/v1/principals", true},
		{"principal read", "/v1/principals/" + userUUID, false},
		{"principal credentials", "/v1/principals/" + userUUID + "/credentials", true},
		{"party profiles", "/v1/parties/" + g.uuid + "/profiles", true},
		{"party authn policy", "/v1/parties/" + g.uuid + "/authn-policy", false},
		{"party credential authorizations", "/v1/parties/" + g.uuid + "/credential-authorizations", true},
	}
	for _, c := range reads {
		t.Run(c.name+" answers 200", func(t *testing.T) {
			r := app.call(t, http.MethodGet, c.path, tok, nil, nil)
			r.wantStatus(t, http.StatusOK)
			body := strings.TrimSpace(string(r.raw))
			if body == "" || body == "{}" || body == "null" {
				t.Fatalf("GET %s: empty body %q", c.path, body)
			}
			if c.nonEmpty && (strings.Contains(body, `":[]`) || strings.Contains(body, `"total":0`)) {
				t.Errorf("GET %s: no data in %s", c.path, body)
			}
		})
	}

	any1 := "11111111-1111-1111-1111-111111111111"
	writes := []struct{ method, path string }{
		{http.MethodPost, "/v1/principals/" + userUUID + "/disable"},
		{http.MethodPost, "/v1/principals/" + userUUID + "/enable"},
		{http.MethodPost, "/v1/principals/" + userUUID + "/credentials/api-keys"},
		{http.MethodPost, "/v1/principals/" + userUUID + "/credentials/ssh-keys"},
		{http.MethodDelete, "/v1/principals/" + userUUID + "/credentials/" + credUUID},
		{http.MethodPost, "/v1/parties/" + g.uuid + "/profiles"},
		{http.MethodPost, "/v1/parties/" + g.uuid + "/managed-users"},
		{http.MethodPut, "/v1/parties/" + g.uuid + "/authn-policy"},
		{http.MethodPut, "/v1/parties/" + g.uuid + "/credential-authorizations/" + credUUID},
		{http.MethodDelete, "/v1/parties/" + g.uuid + "/credential-authorizations/" + credUUID},
		{http.MethodPut, "/v1/parties/" + g.uuid + "/confinements/" + credUUID},
		{http.MethodDelete, "/v1/parties/" + g.uuid + "/confinements/" + credUUID},
		{http.MethodPatch, "/v1/profiles/" + any1},
	}
	for _, w := range writes {
		t.Run(w.method+" "+w.path+" is not mounted", func(t *testing.T) {
			got := app.call(t, w.method, w.path, tok, `{}`, nil)
			if got.status != http.StatusNotFound && got.status != http.StatusMethodNotAllowed {
				t.Errorf("%s %s = %d, want 404 (405 on a path whose read is mounted): %s", w.method, w.path, got.status, got.raw)
			}
		})
	}
}
