//go:build integration

package integration

// The mod_users tables, and the one definer function, a client app in remote
// host mode reads once the host-only write routes are unmounted. The whole
// mounted surface runs under a restricted login role (USAGE on mod_users and
// public, SELECT on the public tables, EXECUTE on the definer entry points, and
// SELECT on a given mod_users table set), against data that makes every query
// touch its tables: credentials of each kind, an OIDC credential, a party
// policy, a credential authorization and a service account holding an API key
// whose client-credentials token the authenticator verifies.
//
// The managed-app grant set (appRoleTables) serves every call. Withholding one
// member of it breaks exactly the calls in withheldTableBreaks with SQLSTATE
// 42501 on that table, so the test fails if a listed call stops breaking (the
// table became unneeded), if the full set cannot serve the surface, or if
// a call breaks on another object (a further table is needed). The
// credential list routes read the per-kind columns of cred_password,
// cred_ssh_key and cred_api_key through mod_users.credential_safe_details, so
// the role holds none of those tables; withholding EXECUTE on that function
// breaks the credential lists. The client-credentials verification runs
// mod_users.credential_liveness (SECURITY INVOKER), which joins
// mod_users.credential_kinds for the credential's base ACR, so credential_kinds
// is part of the minimal set.
//
//	every call under the managed-app grant set                      TestClientAppTableReads_MinimalSet / full set
//	withholding each table breaks its named calls (42501)           TestClientAppTableReads_MinimalSet / without <table>
//	withholding EXECUTE on credential_safe_details breaks the lists TestClientAppTableReads_MinimalSet / without credential_safe_details
//	no grant on the OIDC, origin, session, challenge, key tables    TestClientAppTableReads_MinimalSet / role holds no unneeded table
//	credentials route: no hash or key material, same body as host   TestClientAppTableReads_CredentialsNoSecrets

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Names of the calls of the client app surface.
const (
	callAuthenticator   = "authenticator (child token)"
	callClientCredsAuth = "authenticator (client-credentials token)"
	callHostDiscovery   = "GET /v1/auth/host"
	callOIDCBoot        = "remote OIDC boot refresh"
	callMeRead          = "GET /v1/me/"
	callMeIdentifiers   = "GET /v1/me/identifiers"
	callMeCredentials   = "GET /v1/me/credentials"
	callPrincipalsList  = "GET /v1/principals"
	callPrincipalRead   = "GET /v1/principals/{uuid}"
	callPrincipalCreds  = "GET /v1/principals/{uuid}/credentials"
	callPartyProfiles   = "GET /v1/parties/{party_uuid}/profiles"
	callPartyPolicy     = "GET /v1/parties/{party_uuid}/authn-policy"
	callPartyAuthorized = "GET /v1/parties/{party_uuid}/credential-authorizations"
)

// allUsersReads is every call that reads mod_users.users or
// mod_users.user_identifiers: the authenticator for either token kind (its
// principal and profile resolution), /v1/me and every principals and parties read.
var allUsersReads = []string{
	callAuthenticator, callClientCredsAuth, callMeRead, callMeIdentifiers, callMeCredentials, callPrincipalsList,
	callPrincipalRead, callPrincipalCreds, callPartyProfiles, callPartyPolicy, callPartyAuthorized,
}

// withheldTableBreaks: for each table of the managed-app grant set, the calls
// that fail with SQLSTATE 42501 on that table when it alone is withheld.
// credential_kinds is in the set because credential_liveness, which verifies a
// client-credentials token, joins it for the credential's base ACR; withholding
// it breaks that verification.
var withheldTableBreaks = map[string][]string{
	"users":                           allUsersReads,
	"user_identifiers":                allUsersReads,
	"credential_kinds":                {callClientCredsAuth},
	"credentials":                     {callMeCredentials, callPrincipalCreds, callPartyAuthorized, callClientCredsAuth},
	"cred_oidc":                       {callMeCredentials, callPrincipalCreds},
	"party_authn_policies":            {callPartyPolicy},
	"credential_party_authorizations": {callPartyAuthorized},
}

// unneededTables are the mod_users tables no call of the surface reads: the
// restricted role holds no SELECT on any of them.
var unneededTables = []string{
	"oidc_config", "oidc_providers", "app_client_origins", "sessions", "session_factors",
	"session_refresh_tokens", "auth_challenges", "auth_signing_keys", "host_session_cookies",
	"cred_password", "cred_ssh_key", "cred_api_key", "cred_email_otp", "cred_anon",
}

// seedSafeCredentialKinds gives the principal an ssh key, an api key and an
// OIDC credential (its password exists already), each with the secret columns
// the credential list must never show. It returns the secret strings and the
// ssh public key and api client id the list shows.
func (s *stack) seedSafeCredentialKinds(t *testing.T, principalID int64) (secrets []string, publicKey, clientID string) {
	t.Helper()
	sshCred := s.scanInt64(t, "ssh credential",
		`INSERT INTO mod_users.credentials (principal_id, kind, label) VALUES ($1, 'ssh_key', 'laptop') RETURNING id`, principalID)
	publicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5" + uniq("key")
	s.exec(t, "ssh key", `INSERT INTO mod_users.cred_ssh_key (credential_id, fingerprint_sha256, key_type, public_key)
		VALUES ($1, $2, 'ssh-ed25519', $3)`, sshCred, "SHA256:"+uniq("fp"), publicKey)

	apiCred := s.scanInt64(t, "api credential",
		`INSERT INTO mod_users.credentials (principal_id, kind, label) VALUES ($1, 'api_key', 'ci') RETURNING id`, principalID)
	clientID = uniq("client-")
	secretHash := "api-secret-hash-" + uniq("h")
	s.exec(t, "api key", `INSERT INTO mod_users.cred_api_key (credential_id, client_id, secret_hash) VALUES ($1, $2, $3)`,
		apiCred, clientID, secretHash)

	oidcCred := s.scanInt64(t, "oidc credential",
		`INSERT INTO mod_users.credentials (principal_id, kind, label) VALUES ($1, 'oidc', 'idp') RETURNING id`, principalID)
	s.exec(t, "oidc", `INSERT INTO mod_users.cred_oidc (credential_id, provider_id, issuer, subject, email_at_link)
		VALUES ($1, 'google', $2, $3, $4)`, oidcCred, "https://issuer.example/"+uniq("i"), uniq("sub"), uniq("e")+"@example.test")

	var pwHash string
	if err := s.pool.QueryRow(context.Background(),
		`SELECT hash FROM mod_users.cred_password WHERE principal_id = $1 AND active`, principalID).Scan(&pwHash); err != nil {
		t.Fatalf("password hash: %v", err)
	}
	return []string{pwHash, secretHash}, publicKey, clientID
}

// surface is the seeded data one run of the client app surface reads.
type surface struct {
	host        *instance
	rdrTok      tokens
	rdrProfile  int64
	partyUUID   string
	managedUUID string
	secrets     []string
	publicKey   string
	clientID    string
	serviceAcct serviceAccount
}

func newSurface(t *testing.T) *surface {
	t.Helper()
	sf := &surface{host: newHostInstance(t)}
	// The reader administers a party (an owned-scope manage grant on it), so
	// every read is permitted; the refusal under test is the database's. The
	// party holds a managed user with a password, an ssh key, an api key and an
	// OIDC credential, a profile, an authentication policy and an authorized
	// credential; the reader holds the same credential kinds itself.
	g := env.newGateParty(t)
	rdr := env.registerVerified(t)
	sf.rdrTok, sf.rdrProfile = env.makeOwnedAdmin(t, rdr, g.id)
	managedEmail := uniq("managed") + "@example.test"
	managedID := env.seedManagedUser(t, g.id, managedEmail, "managed-password-1")
	env.seedPartyProfile(t, managedID, g.id, "active")
	env.setPolicy(t, g, map[string]any{"credential_rule": "any"}).wantStatus(t, http.StatusOK)
	credUUID := env.credentialUUID(t, env.login(t, account{Email: managedEmail, Password: "managed-password-1"}).access(), "password")
	env.do(t, http.MethodPut, g.path("/credential-authorizations/"+credUUID), g.adminTok.access(), nil).wantStatus(t, http.StatusOK)

	sf.secrets, sf.publicKey, sf.clientID = env.seedSafeCredentialKinds(t, managedID)
	rdrSecrets, _, _ := env.seedSafeCredentialKinds(t, env.principalID(t, rdr.Email))
	sf.secrets = append(sf.secrets, rdrSecrets...)
	sf.serviceAcct = env.seedServiceAccount(t)
	sf.partyUUID = g.uuid
	sf.managedUUID = env.entityUUID(t, managedID)
	return sf
}

// outcome is the result of one call: whether it succeeded and the messages of
// the SQLSTATE 42501 refusals its statements met.
type outcome struct {
	ok     bool
	denied []string
	detail string
}

// run composes a client app over a restricted role holding exactly g, signs
// the reader in at the host for it, and drives every call of the surface.
func (sf *surface) run(t *testing.T, g restrictedGrants) (*clientApp, map[string]outcome) {
	t.Helper()
	app := newClientAppGrants(t, sf.host.url(), g)
	env.grantLogin(t, sf.rdrProfile, app.id)
	_, code, _ := sf.host.call(t, http.MethodPost, "/v1/session/authorize", sf.rdrTok.access(), authorizeReq(app.slug, "s"), sameOrigin).redirect(t)
	child := sf.host.call(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code), clientSPA(app.url())).wantStatus(t, http.StatusOK).tok(t)
	tok := child.access()

	got := map[string]outcome{}
	httpCall := func(name, path, token string) {
		app.trace.reset()
		r := app.call(t, http.MethodGet, path, token, nil, nil)
		body := strings.TrimSpace(string(r.raw))
		o := outcome{ok: r.status == http.StatusOK && body != "" && body != "{}" && body != "null", denied: app.trace.denied()}
		if !o.ok {
			o.detail = fmt.Sprintf("status %d", r.status)
		}
		got[name] = o
	}

	// The authenticator path: a child token's liveness check.
	app.trace.reset()
	req := httptest.NewRequest(http.MethodGet, "/v1/x", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	_, aerr := app.st.authn.Authenticate(req)
	ao := outcome{ok: aerr == nil, denied: app.trace.denied()}
	if aerr != nil {
		ao.detail = aerr.Error()
	}
	got[callAuthenticator] = ao

	// The authenticator path: a client-credentials token's liveness check. The
	// service account's API key is exchanged at the host for a token whose
	// audience is the client app, which the service account's profile may sign in to.
	env.grantLogin(t, sf.serviceAcct.ProfileID, app.id)
	ccBody := clientCredentials(sf.serviceAcct)
	ccBody["app"] = app.slug
	ccToken := sf.host.call(t, http.MethodPost, "/v1/auth/token", "", ccBody, nil).wantStatus(t, http.StatusOK).tok(t).access()
	app.trace.reset()
	ccReq := httptest.NewRequest(http.MethodGet, "/v1/x", nil)
	ccReq.Header.Set("Authorization", "Bearer "+ccToken)
	_, ccerr := app.st.authn.Authenticate(ccReq)
	cco := outcome{ok: ccerr == nil, denied: app.trace.denied()}
	if ccerr != nil {
		cco.detail = ccerr.Error()
	}
	got[callClientCredsAuth] = cco

	httpCall(callHostDiscovery, "/v1/auth/host", "")

	// The remote OIDC boot refresh.
	app.trace.reset()
	h := app.st.onboarding
	if !h.IsRemoteHost() {
		t.Fatal("the client app's OIDC handler is not a client app")
	}
	berr := h.RefreshState(context.Background())
	if berr == nil {
		berr = h.ApplyDBOverridesToOAuth(context.Background())
	}
	bo := outcome{ok: berr == nil, denied: app.trace.denied()}
	if berr != nil {
		bo.detail = berr.Error()
	}
	got[callOIDCBoot] = bo

	httpCall(callMeRead, "/v1/me/", tok)
	httpCall(callMeIdentifiers, "/v1/me/identifiers", tok)
	httpCall(callMeCredentials, "/v1/me/credentials", tok)
	httpCall(callPrincipalsList, "/v1/principals", tok)
	httpCall(callPrincipalRead, "/v1/principals/"+sf.managedUUID, tok)
	httpCall(callPrincipalCreds, "/v1/principals/"+sf.managedUUID+"/credentials", tok)
	httpCall(callPartyProfiles, "/v1/parties/"+sf.partyUUID+"/profiles", tok)
	httpCall(callPartyPolicy, "/v1/parties/"+sf.partyUUID+"/authn-policy", tok)
	httpCall(callPartyAuthorized, "/v1/parties/"+sf.partyUUID+"/credential-authorizations", tok)
	return app, got
}

// failing returns the sorted names of the calls that did not succeed.
func failing(got map[string]outcome) []string {
	var out []string
	for name, o := range got {
		if !o.ok {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func without(list []string, drop string) []string {
	var out []string
	for _, v := range list {
		if v != drop {
			out = append(out, v)
		}
	}
	return out
}

func TestClientAppTableReads_MinimalSet(t *testing.T) {
	sf := newSurface(t)

	t.Run("full set", func(t *testing.T) {
		app, got := sf.run(t, managedAppGrants())
		for name, o := range got {
			if !o.ok || len(o.denied) > 0 {
				t.Errorf("%s under the managed-app grant set: ok=%v denied=%v %s", name, o.ok, o.denied, o.detail)
			}
		}
		t.Run("role holds no unneeded table", func(t *testing.T) {
			for _, tbl := range unneededTables {
				var n int64
				err := app.st.pool.QueryRow(context.Background(),
					fmt.Sprintf(`SELECT count(*) FROM mod_users.%s`, pgx.Identifier{tbl}.Sanitize())).Scan(&n)
				if code, _ := pgCode(err); code != "42501" {
					t.Errorf("SELECT on mod_users.%s: err = %v, want SQLSTATE 42501", tbl, err)
				}
			}
		})
	})

	for _, tbl := range appRoleTables {
		t.Run("without "+tbl, func(t *testing.T) {
			g := restrictedGrants{tables: without(appRoleTables, tbl), execs: definerEntryPoints}
			_, got := sf.run(t, g)
			want := append([]string(nil), withheldTableBreaks[tbl]...)
			sort.Strings(want)
			if have := failing(got); !reflect.DeepEqual(have, want) {
				t.Errorf("calls failing without %s:\n got  %v\n want %v", tbl, have, want)
			}
			for name, o := range got {
				if o.ok {
					continue
				}
				if len(o.denied) == 0 {
					t.Errorf("%s failed without %s but not with SQLSTATE 42501: %s", name, tbl, o.detail)
				}
				for _, msg := range o.denied {
					if !strings.HasSuffix(msg, "table "+tbl) {
						t.Errorf("%s without %s was refused on another object: %q", name, tbl, msg)
					}
				}
			}
		})
	}

	t.Run("without credential_safe_details", func(t *testing.T) {
		g := restrictedGrants{tables: appRoleTables, execs: without(definerEntryPoints, credentialSafeDetailsFn)}
		_, got := sf.run(t, g)
		want := []string{callMeCredentials, callPrincipalCreds}
		sort.Strings(want)
		if have := failing(got); !reflect.DeepEqual(have, want) {
			t.Errorf("calls failing without EXECUTE on credential_safe_details:\n got  %v\n want %v", have, want)
		}
		for _, name := range want {
			o := got[name]
			if len(o.denied) == 0 || !strings.Contains(o.denied[0], "credential_safe_details") {
				t.Errorf("%s: denied = %v, want a refusal on function credential_safe_details", name, o.denied)
			}
		}
	})
}

func TestClientAppTableReads_CredentialsNoSecrets(t *testing.T) {
	sf := newSurface(t)
	app := newClientAppGrants(t, sf.host.url(), managedAppGrants())
	env.grantLogin(t, sf.rdrProfile, app.id)
	_, code, _ := sf.host.call(t, http.MethodPost, "/v1/session/authorize", sf.rdrTok.access(), authorizeReq(app.slug, "s"), sameOrigin).redirect(t)
	tok := sf.host.call(t, http.MethodPost, "/v1/auth/handoff", "", handoffBody(code), clientSPA(app.url())).wantStatus(t, http.StatusOK).tok(t).access()

	for _, route := range []struct{ name, path string }{
		{"principal credentials", "/v1/principals/" + sf.managedUUID + "/credentials"},
		{"self credentials", "/v1/me/credentials"},
	} {
		t.Run(route.name, func(t *testing.T) {
			remote := app.call(t, http.MethodGet, route.path, tok, nil, nil).wantStatus(t, http.StatusOK)
			body := string(remote.raw)
			for _, secret := range sf.secrets {
				if strings.Contains(body, secret) {
					t.Errorf("response carries secret material %q", secret)
				}
			}
			for _, field := range []string{"hash", "secret", "password"} {
				if strings.Contains(strings.ToLower(strings.ReplaceAll(body, `"kind":"password"`, "")), field) {
					t.Errorf("response mentions %q: %s", field, body)
				}
			}
			var list struct {
				Credentials []map[string]any `json:"credentials"`
			}
			remote.into(t, &list)
			kinds := map[string]map[string]any{}
			for _, c := range list.Credentials {
				kinds[fmt.Sprint(c["kind"])] = c
			}
			for _, k := range []string{"password", "ssh_key", "api_key", "oidc"} {
				if kinds[k] == nil {
					t.Errorf("no %s credential in %s", k, body)
				}
			}

			// The host (full-privilege) mode answers the same body for the same
			// reader: the projection does not change the response shape.
			hostBody := sf.host.call(t, http.MethodGet, route.path, sf.rdrTok.access(), nil, nil).wantStatus(t, http.StatusOK)
			var hostList struct {
				Credentials []map[string]any `json:"credentials"`
			}
			hostBody.into(t, &hostList)
			if !reflect.DeepEqual(list, hostList) {
				t.Errorf("client app and host answer differently:\n app  %s\n host %s", remote.raw, hostBody.raw)
			}
		})
	}

	t.Run("principal credentials shows the key and client id", func(t *testing.T) {
		body := string(app.call(t, http.MethodGet, "/v1/principals/"+sf.managedUUID+"/credentials", tok, nil, nil).wantStatus(t, http.StatusOK).raw)
		for _, want := range []string{sf.publicKey, sf.clientID} {
			if !strings.Contains(body, want) {
				t.Errorf("response lacks %q: %s", want, body)
			}
		}
	})
}
