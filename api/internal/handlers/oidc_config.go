// Package handlers — oidc_config endpoints cover the onboarding flow.
// The operator starts with an unconfirmed boot state and no operator
// party, retrieves the one-time setup token from the server logs (or, in
// localhost mode, from the /setup-token endpoint), and uses it both to
// bootstrap the deployment (POST /v1/bootstrap) and to confirm a
// provider selection here. The token stays active while either step is
// pending (decision U9): whichever of the two completes last clears the
// setup-token hash. The OIDC configuration routes accept the token only
// while OIDC is unconfirmed; once confirmed they require an operator admin
// session, even while the bootstrap is pending (POST /v1/bootstrap alone
// keeps the token live then). A successful confirm recomputes BootState and (via
// Rebuild) refreshes the OAuth registry so /v1/auth/oidc/* starts serving
// real traffic without a process restart.
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/moduleforge/core-api/apiresp"
	coredb "github.com/moduleforge/core-model/db"
	"github.com/moduleforge/mod-users/api/internal/auth"
	"github.com/moduleforge/mod-users/api/internal/config"
	"github.com/moduleforge/mod-users/api/internal/server"
	db "github.com/moduleforge/mod-users/model/db"
)

// OIDCConfigQuerier is the narrow subset of db.Querier this handler
// actually uses. Declared here so handler tests can supply an
// in-memory fake without importing pgx; production wires *db.Queries,
// which satisfies this interface by virtue of sqlc's emit_interface.
type OIDCConfigQuerier interface {
	GetOIDCConfig(ctx context.Context) (db.GetOIDCConfigRow, error)
	// UpdateOIDCConfig persists the singleton's opt-out flag. The
	// per-provider enabled JSONB that used to live here was removed in
	// 9.16 — see SetOIDCProviderEnabled on the providers querier.
	UpdateOIDCConfig(ctx context.Context, optOut bool) error
	SetSetupTokenHash(ctx context.Context, setupTokenHash pgtype.Text) error
	ClearSetupTokenHash(ctx context.Context) error
	// SetOIDCProviderEnabled is the per-provider toggle path — canonical
	// source of "enabled" since 9.16. Creates a row with only the
	// enabled flag set if none exists; otherwise updates only that
	// column. Lives on this interface (rather than a separate one) so
	// Confirm can write enabled + opt-out in a single dep.
	SetOIDCProviderEnabled(ctx context.Context, arg db.SetOIDCProviderEnabledParams) error
	// ListOIDCProviders is consumed via config.LoadMergedProviders to
	// build the merged registry read by buildProviderViews and
	// buildStatusProviders (since 9.16 the enabled flag lives on each
	// row, so status needs per-row visibility).
	ListOIDCProviders(ctx context.Context) ([]db.ListOIDCProvidersRow, error)
}

// PlatformSettingsReader reads mod-core's platform_settings singleton.
// *coredb.Queries satisfies it.
type PlatformSettingsReader interface {
	GetPlatformSettings(ctx context.Context) (coredb.PlatformSetting, error)
}

// OIDCConfigDeps is the set of collaborators the OIDC config handler
// needs. Passed in to keep the handler testable (swap in-memory fakes
// for queries and oauth without importing pgx in tests) and to keep
// main.go wiring explicit.
type OIDCConfigDeps struct {
	Queries      OIDCConfigQuerier
	OAuth        *auth.OAuth
	EnvRegistry  config.ProviderRegistry
	EnvNoOIDCEnv bool
	TokenDisplay config.TokenDisplay
	// AdminChecker is an optional second authorization path for
	// /confirm and the provider routes — when non-nil, a request arriving
	// with an operator administrator session (an operator profile holding
	// wildcard manage; see BootstrapService.IsOperatorAdmin) is allowed
	// to configure without a setup token.
	// Returns:
	//   (true, nil)  — caller is an authenticated admin; authorize.
	//   (false, nil) — no session or not an admin; fall through to
	//                  the setup-token path (not an error).
	//   (_,     err) — internal fault validating the session; surface
	//                  as 500 (do not silently degrade).
	AdminChecker func(r *http.Request) (isAdmin bool, err error)
	// Platform reads platform_settings.operator_party_id, which decides
	// whether the bootstrap is still pending: the setup token is active
	// while the operator party is unset or OIDC is unconfirmed (U9). nil
	// treats the deployment as bootstrapped (the token then follows the
	// OIDC state alone); production wiring always supplies it.
	Platform PlatformSettingsReader
	// Remote is the authorization host this deployment delegates sign-in to
	// (config.AuthConfig.RemoteHost), nil when the deployment is its own
	// host. A client app neither configures OIDC nor bootstraps: it mounts no
	// onboarding or bootstrap route and mints no setup token.
	Remote *config.RemoteHost
}

// OIDCConfigHandler groups the three endpoints (/status, /confirm,
// /saved) plus the optional /setup-token route and the
// RequireOIDCConfirmed status callback. All methods are safe for
// concurrent use.
type OIDCConfigHandler struct {
	deps OIDCConfigDeps

	mu           sync.RWMutex
	cachedDB     db.GetOIDCConfigRow
	cachedBoot   config.BootStateResult
	bootstrapped bool   // platform_settings.operator_party_id is set (cached by RefreshState).
	currentPlain string // plaintext setup token kept in-memory for /setup-token; cleared once the token is.
}

// NewOIDCConfigHandler constructs the handler. Callers MUST call
// RefreshState before serving: the cache starts unpopulated, and a handler
// whose cache was never populated rejects every token. The refresh makes the
// initial cached snapshot reflect current DB + OAuth init outcomes;
// RequireOIDCConfirmed then reads from the cache. The only exception is a
// handler that is switched to the externally-managed state with
// MarkExternallyManaged, which needs no database read.
func NewOIDCConfigHandler(deps OIDCConfigDeps) *OIDCConfigHandler {
	return &OIDCConfigHandler{deps: deps, bootstrapped: deps.Platform == nil}
}

// RefreshState reads the oidc_config row, merges env + DB provider
// rows, and recomputes BootState. Called once at boot and once after
// every state-changing request (confirm, provider CRUD). A client app of a
// remote authorization host has no local OIDC onboarding, so it caches
// BootStateConfirmedOptOut and reads no database table.
func (h *OIDCConfigHandler) RefreshState(ctx context.Context) error {
	if h.IsRemoteHost() {
		h.MarkExternallyManaged()
		return nil
	}
	row, err := h.deps.Queries.GetOIDCConfig(ctx)
	if err != nil {
		return err
	}
	state, err := h.computeBootState(ctx, row)
	if err != nil {
		return err
	}
	bootstrapped, err := h.readBootstrapped(ctx)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.cachedDB = row
	h.cachedBoot = state
	h.bootstrapped = bootstrapped
	h.mu.Unlock()
	return nil
}

// computeBootState merges env + DB provider rows and derives the BootState
// for row. It touches no handler state, so a caller can use the result as a
// local value without writing the shared cache.
func (h *OIDCConfigHandler) computeBootState(ctx context.Context, row db.GetOIDCConfigRow) (config.BootStateResult, error) {
	merged, err := h.mergedProviders(ctx)
	if err != nil {
		return config.BootStateResult{}, err
	}
	return config.DetermineBootState(
		h.buildProviderViews(merged),
		config.DBConfigView{OptOut: row.OptOut},
		h.deps.EnvNoOIDCEnv,
	), nil
}

// mergedProviders merges the env registry with the oidc_providers override
// rows. A client app of a remote authorization host runs no OIDC sign-in, so
// it merges the env registry alone and reads no oidc_providers row: its
// database role needs no access to that table or its client secrets.
func (h *OIDCConfigHandler) mergedProviders(ctx context.Context) (map[string]*config.MergedProvider, error) {
	if h.IsRemoteHost() {
		return config.MergeEnvProviders(h.deps.EnvRegistry), nil
	}
	return config.LoadMergedProviders(ctx, h.deps.EnvRegistry, h.deps.Queries)
}

// readBootstrapped reads whether the operator party is set; true when no
// Platform reader is wired.
func (h *OIDCConfigHandler) readBootstrapped(ctx context.Context) (bool, error) {
	if h.deps.Platform == nil {
		return true, nil
	}
	settings, err := h.deps.Platform.GetPlatformSettings(ctx)
	if err != nil {
		return false, fmt.Errorf("oidc config: load platform settings: %w", err)
	}
	return settings.OperatorPartyID.Valid, nil
}

// refreshBootstrapped re-reads the operator-party flag alone (no OIDC
// state), for paths that may run before RefreshState or after another
// process bootstrapped.
func (h *OIDCConfigHandler) refreshBootstrapped(ctx context.Context) error {
	bootstrapped, err := h.readBootstrapped(ctx)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.bootstrapped = bootstrapped
	h.mu.Unlock()
	return nil
}

// tokenActiveLocked reports whether the setup token should be live: the
// bootstrap is pending or OIDC is unconfirmed (decision U9). Caller holds
// h.mu.
func (h *OIDCConfigHandler) tokenActiveLocked() bool {
	return !h.bootstrapped || !h.cachedBoot.State.Confirmed()
}

// IsRemoteHost reports whether the deployment is a client app of a remote
// authorization host, in which case it has no OIDC onboarding, no bootstrap
// and no setup token.
func (h *OIDCConfigHandler) IsRemoteHost() bool {
	return h.deps.Remote != nil
}

// Bootstrapped reports the cached operator-party flag.
func (h *OIDCConfigHandler) Bootstrapped() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.bootstrapped
}

// SetupTokenActive reports whether the setup token is live under the
// cached state (bootstrap pending or OIDC unconfirmed).
func (h *OIDCConfigHandler) SetupTokenActive() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.tokenActiveLocked()
}

// ApplyDBOverridesToOAuth re-runs OAuth.Rebuild using the merged
// registry so DB-layer disables / overrides (e.g. "microsoft off" saved
// last session) are reflected in OAuth.EnabledProviders() on first
// serve. A no-op when no DB rows disagree with env.
//
// Call once after RefreshState at boot; Confirm and the providers
// handler handle the runtime case inline. A client app of a remote
// authorization host has no DB override layer to apply: it only refreshes the
// cached state.
func (h *OIDCConfigHandler) ApplyDBOverridesToOAuth(ctx context.Context) error {
	if h.IsRemoteHost() {
		return h.RefreshState(ctx)
	}
	merged, err := config.LoadMergedProviders(ctx, h.deps.EnvRegistry, h.deps.Queries)
	if err != nil {
		return err
	}
	registry := config.MergedRegistry(merged)
	if err := h.deps.OAuth.Rebuild(ctx, registry); err != nil {
		return err
	}
	// The rebuild may have flipped InitOK for the retained set; refresh.
	return h.RefreshState(ctx)
}

// CurrentState returns a snapshot suitable for the
// RequireOIDCConfirmed middleware. Cheap (in-memory read); RefreshState
// is called on state-changing paths, not on every middleware pass.
func (h *OIDCConfigHandler) CurrentState() config.BootState {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.cachedBoot.State
}

// MarkExternallyManaged marks the cached boot state confirmed without
// touching the database (design item E1). It is for a host app whose
// sign-in is handled by an external platform (MFManager's managed
// mode), where local OIDC onboarding does not apply — the app runs no
// local OIDC providers, so BootStateConfirmedOptOut is semantically
// exact. It performs no database access, so it is safe to call before
// any querier is wired or reachable. A later RefreshState call, if any
// caller makes one, behaves exactly as today: this method does not
// latch or disable anything, it only sets the initial cached state.
// Must never be called on the standalone path, where local OIDC
// onboarding is the real flow.
func (h *OIDCConfigHandler) MarkExternallyManaged() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cachedBoot = config.BootStateResult{State: config.BootStateConfirmedOptOut}
}

// ----- GET /v1/oidc-config/status ---------------------------------

type statusResponse struct {
	State             string             `json:"state"`
	Confirmed         bool               `json:"confirmed"`
	Providers         []statusProvider   `json:"providers"`
	NoOIDCAccountsEnv bool               `json:"no_oidc_accounts_env"`
	NeedsSetupToken   bool               `json:"needs_setup_token"`
	SavedAt           *pgTimestampString `json:"saved_at,omitempty"`
}

type statusProvider struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Configured  bool   `json:"configured"`
	Enabled     bool   `json:"enabled"`
	InitOK      bool   `json:"init_ok"`
	Error       string `json:"error,omitempty"`
	// CallbackURL is the public-facing OIDC callback for this provider,
	// useful to the admin UI so it can display the value an operator
	// must register at their IdP. Empty when OAuthRedirectBaseURL is
	// unset (OIDC disabled).
	CallbackURL string `json:"callback_url,omitempty"`
}

// Status handles GET /v1/oidc-config/status. It is deliberately
// unauthenticated — the onboarding page needs to render before any
// credentials exist — and the response body is limited to
// operator-visible status, no secrets.
func (h *OIDCConfigHandler) Status(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	boot := h.cachedBoot
	row := h.cachedDB
	h.mu.RUnlock()

	merged, err := config.LoadMergedProviders(r.Context(), h.deps.EnvRegistry, h.deps.Queries)
	if err != nil {
		apiresp.WriteError(w, r, fmt.Errorf("oidc status: load merged providers: %w", err))
		return
	}
	providers := h.buildStatusProviders(merged)

	resp := statusResponse{
		State:             string(boot.State),
		Confirmed:         boot.State.Confirmed(),
		Providers:         providers,
		NoOIDCAccountsEnv: h.deps.EnvNoOIDCEnv,
		NeedsSetupToken:   row.SetupTokenHash.Valid && !boot.State.Confirmed(),
	}
	if row.SavedAt.Valid {
		ts := pgTimestampString(row.SavedAt.Time.UTC().Format("2006-01-02T15:04:05Z"))
		resp.SavedAt = &ts
	}
	server.JSON(w, http.StatusOK, resp)
}

// pgTimestampString exists only so status JSON renders as an ISO-8601
// string rather than the pgtype.Timestamptz Go struct default.
type pgTimestampString string

func (p pgTimestampString) MarshalJSON() ([]byte, error) {
	return json.Marshal(string(p))
}

// ----- GET /v1/oidc-config/setup-token ----------------------------

type setupTokenResponse struct {
	Token string `json:"token"`
}

// SetupToken handles GET /v1/oidc-config/setup-token. Mounted only
// when TOKEN_DISPLAY is {localhost, both}. Response returns the
// plaintext token only for requests whose RemoteAddr parses to a
// loopback address — inside docker this means the operator must exec
// into the container to read the value (e.g.
//
//	docker exec users-module-api wget -qO- http://localhost:8080/v1/oidc-config/setup-token
//
// which is the intended failure mode for remote access). Returns 404
// once the token is no longer active (bootstrap done and OIDC confirmed)
// so a rogue operator can't fish for a stale hash.
func (h *OIDCConfigHandler) SetupToken(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackAddr(r.RemoteAddr) {
		apiresp.WriteError(w, r, apiresp.ErrForbidden)
		return
	}

	h.mu.RLock()
	active := h.tokenActiveLocked()
	tok := h.currentPlainTokenLocked()
	h.mu.RUnlock()
	if !active || tok == "" {
		apiresp.WriteError(w, r, apiresp.ErrNotFound)
		return
	}
	server.JSON(w, http.StatusOK, setupTokenResponse{Token: tok})
}

// currentPlainTokenLocked returns the most recently minted plaintext
// setup token held in memory. We never reconstruct plaintext from the
// stored hash; EnsureSetupToken stashes the plaintext at emission time
// for this endpoint's use. Caller must hold h.mu (read or write).
func (h *OIDCConfigHandler) currentPlainTokenLocked() string {
	return h.currentPlain
}

// setCurrentPlain atomically replaces the in-memory plaintext copy.
// Cleared (empty string) once the token is cleared so a leaking future
// read cannot surface a stale token.
func (h *OIDCConfigHandler) setCurrentPlain(plain string) {
	h.mu.Lock()
	h.currentPlain = plain
	h.mu.Unlock()
}

// ----- POST /v1/oidc-config/confirm -------------------------------

type confirmRequest struct {
	SetupToken       string   `json:"setup_token"`
	EnabledProviders []string `json:"enabled_providers"`
	OptOut           bool     `json:"opt_out"`
}

// Confirm handles POST /v1/oidc-config/confirm. The caller must either
// present a valid setup token (accepted only while OIDC is unconfirmed) or be
// an authenticated operator admin (required once OIDC is confirmed, even
// while the bootstrap is pending).
//
// Error order (credential-in-body route): body-independent credentials (admin
// bearer, then the X-Setup-Token header) are evaluated first (an AdminChecker
// fault is a 500), then the body is decoded (400), then, only if no
// body-independent credential authenticated, the body setup_token is
// verified (401). Documented exception to 401-before-400: a caller with no
// admin session and no header token whose body is malformed gets 400, because
// the body is the only place its credential can be. See authenticateWithBody.
func (h *OIDCConfigHandler) Confirm(w http.ResponseWriter, r *http.Request) {
	var req confirmRequest
	if !h.authenticateWithBody(w, r, "oidc confirm",
		func() bool { return server.Decode(w, r, &req) },
		func() string { return req.SetupToken },
	) {
		return
	}

	// Admin reconfigure edge case: if an authenticated admin re-confirms
	// with a selection that still has a broken provider, the handler
	// returns 200 with the recomputed status payload but the new state
	// flips to InitFailed (strict, Phase 9.10a). The admin's current
	// session remains valid for the process, but RequireOIDCConfirmed
	// will 503 their next /v1/* request. Recovery requires a process
	// restart so EnsureSetupToken can mint a fresh banner token.

	// Normalize the submitted enabled list: lowercase, drop unknown IDs,
	// dedupe. Empty list implies opt-out semantics (no OIDC available).
	wanted := normalizeEnabledSet(h.deps.EnvRegistry, req.EnabledProviders)
	optOut := req.OptOut || len(wanted) == 0

	// Persist per-provider enabled flags on oidc_providers (the canonical
	// source of truth since 9.16). For each env-known provider, write the
	// toggle value; SetOIDCProviderEnabled is an upsert that leaves other
	// columns untouched so field-level overrides from the Edit modal are
	// preserved.
	for id := range h.deps.EnvRegistry {
		if err := h.deps.Queries.SetOIDCProviderEnabled(r.Context(), db.SetOIDCProviderEnabledParams{
			ID:      id,
			Enabled: wanted[id],
		}); err != nil {
			apiresp.WriteError(w, r, fmt.Errorf("oidc confirm: set provider enabled %q: %w", id, err))
			return
		}
	}

	if err := h.deps.Queries.UpdateOIDCConfig(r.Context(), optOut); err != nil {
		apiresp.WriteError(w, r, fmt.Errorf("oidc confirm: db update: %w", err))
		return
	}

	// Rebuild OAuth with the MERGED registry (env + DB per-row overrides).
	// Critical: using the env-only registry here was the pre-9.16 bug
	// that made an admin's just-saved provider changes disappear when
	// they hit Confirm.
	merged, err := config.LoadMergedProviders(r.Context(), h.deps.EnvRegistry, h.deps.Queries)
	if err != nil {
		apiresp.WriteError(w, r, fmt.Errorf("oidc confirm: load merged providers: %w", err))
		return
	}
	if err := h.deps.OAuth.Rebuild(r.Context(), config.MergedRegistry(merged)); err != nil {
		apiresp.WriteError(w, r, fmt.Errorf("oidc confirm: rebuild oauth: %w", err))
		return
	}

	// Recompute state now that both DB + OAuth have the new view.
	if err := h.RefreshState(r.Context()); err != nil {
		apiresp.WriteError(w, r, fmt.Errorf("oidc confirm: refresh state: %w", err))
		return
	}

	// If the new state is confirmed and the bootstrap is done, clear the
	// setup token: it has served both purposes. While the bootstrap is
	// pending the token stays for POST /v1/bootstrap (decision U9). We do
	// this after the state refresh so the middleware never sees a
	// half-updated view.
	h.clearTokenIfDone(r.Context(), "oidc confirm")

	h.Status(w, r)
}

// clearTokenIfDone clears the setup-token hash and its in-memory
// plaintext once the token is no longer active (bootstrap done and OIDC
// confirmed). Failures are logged, not returned: a hash lingering in the
// database is only ever accepted while the token would be active anyway
// on the routes that still accept it, and the next boot clears it.
func (h *OIDCConfigHandler) clearTokenIfDone(ctx context.Context, op string) {
	if h.SetupTokenActive() {
		return
	}
	if err := h.deps.Queries.ClearSetupTokenHash(ctx); err != nil {
		slog.WarnContext(ctx, op+": clear setup token", "error", err)
		return
	}
	h.setCurrentPlain("")
	if err := h.RefreshState(ctx); err != nil {
		slog.WarnContext(ctx, op+": post-clear refresh", "error", err)
	}
}

// AfterBootstrap is called by the bootstrap route after a successful
// bootstrap committed: it refreshes the cached state (the operator party
// is now set) and clears the setup token when OIDC is already confirmed.
// Otherwise the token stays for the OIDC confirm, which then clears it.
func (h *OIDCConfigHandler) AfterBootstrap(ctx context.Context) error {
	if err := h.RefreshState(ctx); err != nil {
		return err
	}
	h.clearTokenIfDone(ctx, "bootstrap")
	return nil
}

// VerifySetupTokenFresh reports whether token matches the setup-token hash
// currently stored in the database (not the cached copy, so a token
// cleared by another process is refused), with a constant-time compare.
func (h *OIDCConfigHandler) VerifySetupTokenFresh(ctx context.Context, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	row, err := h.deps.Queries.GetOIDCConfig(ctx)
	if err != nil {
		return false, fmt.Errorf("setup token: load oidc config: %w", err)
	}
	return row.SetupTokenHash.Valid && auth.VerifySetupToken(token, row.SetupTokenHash.String), nil
}

// authorizeAmbient checks the credentials that do not depend on the request
// body: an authenticated admin session (AdminChecker) first, so admins doing
// a routine reconfigure never have to fetch a setup token, then the
// X-Setup-Token header. Returns:
//   - (true, nil)  - authenticated; proceed.
//   - (false, nil) - neither credential authenticated; the caller may still
//     present a body setup_token, otherwise 401.
//   - (_,    err)  - AdminChecker or the fresh token check had an internal
//     fault; 500.
func (h *OIDCConfigHandler) authorizeAmbient(r *http.Request) (bool, error) {
	if h.deps.AdminChecker != nil {
		isAdmin, err := h.deps.AdminChecker(r)
		if err != nil {
			return false, err
		}
		if isAdmin {
			return true, nil
		}
	}
	return h.verifySetupToken(r.Context(), r.Header.Get("X-Setup-Token"))
}

// verifySetupToken reports whether token authorizes an OIDC configuration
// route. On these routes the token is accepted only while OIDC is
// unconfirmed: once OIDC is confirmed an operator administrator session is
// required, even while the bootstrap is pending (POST /v1/bootstrap alone
// keeps accepting the token then, decision U9).
//
// Unauthenticated callers reach this path, so it is cheap to refuse: an empty
// token, a cached-invalid hash, or a cached confirmed state is rejected with
// no database read (staleness only matters in the unconfirmed direction, and
// a stale cache errs toward refusing). Otherwise the hash and the confirmed
// state are read fresh into local variables and the decision is made from
// those; the shared cache (cachedDB, cachedBoot, bootstrapped) is never
// written here, so a request cannot overwrite a newer snapshot.
func (h *OIDCConfigHandler) verifySetupToken(ctx context.Context, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	h.mu.RLock()
	cachedHash := h.cachedDB.SetupTokenHash
	cachedConfirmed := h.cachedBoot.State.Confirmed()
	h.mu.RUnlock()
	if !cachedHash.Valid || cachedConfirmed {
		return false, nil
	}
	row, err := h.deps.Queries.GetOIDCConfig(ctx)
	if err != nil {
		return false, fmt.Errorf("setup token: load oidc config: %w", err)
	}
	if !row.SetupTokenHash.Valid {
		return false, nil
	}
	state, err := h.computeBootState(ctx, row)
	if err != nil {
		return false, fmt.Errorf("setup token: compute boot state: %w", err)
	}
	if state.State.Confirmed() {
		return false, nil
	}
	return auth.VerifySetupToken(token, row.SetupTokenHash.String), nil
}

// authorizeBodyless authenticates a route that carries no body (GET/DELETE
// providers): admin session or X-Setup-Token header. It writes the 500
// (AdminChecker fault) or 401 itself and returns false in those cases.
func (h *OIDCConfigHandler) authorizeBodyless(w http.ResponseWriter, r *http.Request, op string) bool {
	ok, err := h.authorizeAmbient(r)
	if err != nil {
		apiresp.WriteError(w, r, fmt.Errorf("%s: authorize: %w", op, err))
		return false
	}
	if !ok {
		apiresp.WriteError(w, r, apiresp.ErrUnauthenticated)
		return false
	}
	return true
}

// authenticateWithBody is the shared credential gate for the routes whose
// credential may travel in the request body (Confirm, provider Create and
// Update). Order:
//
//  1. Body-independent credentials (authorizeAmbient). An AdminChecker fault
//     is a 500.
//  2. decode runs next (400 when it fails; it has already written the
//     response). It runs whether or not step 1 authenticated.
//  3. When step 1 did not authenticate, the body setup token is verified
//     (401).
//
// Documented exception to 401-before-400 (the body carries the credential,
// the same class as POST /auth/login): a caller with no admin session and
// no header token whose body is malformed gets 400, not 401. Callers that
// authenticate by admin session or header token are authenticated before the
// body is read. The stateless shape checks that follow (id pattern, required
// id) run after this gate returns true.
//
// Returns false when it has already written the response.
func (h *OIDCConfigHandler) authenticateWithBody(w http.ResponseWriter, r *http.Request, op string, decode func() bool, bodyToken func() string) bool {
	ambient, err := h.authorizeAmbient(r)
	if err != nil {
		apiresp.WriteError(w, r, fmt.Errorf("%s: authorize: %w", op, err))
		return false
	}
	if !decode() {
		return false
	}
	if ambient {
		return true
	}
	ok, err := h.verifySetupToken(r.Context(), bodyToken())
	if err != nil {
		apiresp.WriteError(w, r, fmt.Errorf("%s: authorize: %w", op, err))
		return false
	}
	if !ok {
		apiresp.WriteError(w, r, apiresp.ErrUnauthenticated)
		return false
	}
	return true
}

// ----- GET /v1/oidc-config/saved ---------------------------------

type savedResponse struct {
	EnabledProviders map[string]bool    `json:"enabled_providers"`
	OptOut           bool               `json:"opt_out"`
	SavedAt          *pgTimestampString `json:"saved_at,omitempty"`
}

// Saved handles GET /v1/oidc-config/saved. Powers the GUI "revert"
// button — returns the current per-provider enabled state aggregated
// from oidc_providers rows so the client can restore toggle state
// without re-posting.
func (h *OIDCConfigHandler) Saved(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	row := h.cachedDB
	h.mu.RUnlock()

	merged, err := config.LoadMergedProviders(r.Context(), h.deps.EnvRegistry, h.deps.Queries)
	if err != nil {
		apiresp.WriteError(w, r, fmt.Errorf("oidc saved: load merged providers: %w", err))
		return
	}
	enabled := make(map[string]bool, len(merged))
	for id, m := range merged {
		enabled[id] = m.MergedEnabled()
	}
	resp := savedResponse{
		EnabledProviders: enabled,
		OptOut:           row.OptOut,
	}
	if row.SavedAt.Valid {
		ts := pgTimestampString(row.SavedAt.Time.UTC().Format("2006-01-02T15:04:05Z"))
		resp.SavedAt = &ts
	}
	server.JSON(w, http.StatusOK, resp)
}

// ----- Setup token lifecycle helpers -----------------------------

// EnsureSetupToken maintains the invariant "at most one live setup
// token exists while the token is active" — the bootstrap is pending
// (platform_settings.operator_party_id NULL) or OIDC is unconfirmed,
// including the opt-out and externally-managed boot states (decision U9).
// It has three branches while the token is active:
//
//  1. DB hash missing — first-boot path: generate a new token, persist
//     its hash, stash the plaintext in memory, return the plaintext so
//     the caller can emit the banner.
//  2. DB hash present but no in-memory plaintext — restart path: the
//     prior process died before (or just after) emitting its banner and
//     the plaintext was unrecoverable anyway. Rotate the token so the
//     operator has a recoverable value; the one-time-use property is
//     unchanged because the old plaintext was already lost.
//  3. DB hash present and in-memory plaintext already held — same
//     process called EnsureSetupToken twice. Return "" so the banner is
//     not re-emitted for a no-op.
//
// When the token is not active the method idempotently ensures the DB
// hash is cleared and returns "".
func (h *OIDCConfigHandler) EnsureSetupToken(ctx context.Context) (string, error) {
	if h.IsRemoteHost() {
		// A client app has no setup token: it mints none, reads nothing and
		// writes nothing.
		return "", nil
	}
	if err := h.refreshBootstrapped(ctx); err != nil {
		return "", err
	}
	h.mu.RLock()
	active := h.tokenActiveLocked()
	hash := h.cachedDB.SetupTokenHash
	plainInMem := h.currentPlain
	h.mu.RUnlock()

	if !active {
		// Idempotently make sure the DB hash is cleared.
		if hash.Valid {
			if err := h.deps.Queries.ClearSetupTokenHash(ctx); err != nil {
				return "", err
			}
			if err := h.RefreshState(ctx); err != nil {
				return "", err
			}
		}
		return "", nil
	}

	// Active & DB hash present & in-memory plaintext already held:
	// same-process repeat call. Nothing to do, don't re-emit the banner.
	if hash.Valid && plainInMem != "" {
		return "", nil
	}

	// Either the DB has no hash (first-boot path) or the DB has a hash
	// but we have no plaintext (restart path). Both paths mint a fresh
	// token; the restart path additionally overwrites the stored hash.
	// Before overwriting we clear the existing hash so SetSetupTokenHash
	// replaces rather than races with a stale value — SetSetupTokenHash
	// is an UPDATE so this is belt-and-braces, but the explicit clear
	// also drops the old SetupTokenCreatedAt in the fake-querier tests.
	if hash.Valid {
		if err := h.deps.Queries.ClearSetupTokenHash(ctx); err != nil {
			return "", err
		}
	}

	plain, digest, err := auth.GenerateSetupToken()
	if err != nil {
		return "", err
	}
	if err := h.deps.Queries.SetSetupTokenHash(ctx, pgtype.Text{String: digest, Valid: true}); err != nil {
		return "", err
	}
	h.setCurrentPlain(plain)
	if err := h.RefreshState(ctx); err != nil {
		return "", err
	}
	return plain, nil
}

// ----- Helpers --------------------------------------------------

// buildProviderViews turns the merged-registry view into the
// ProviderInitView slice DetermineBootState consumes. Enabled is read
// from each provider's MergedEnabled() — which consults
// oidc_providers.enabled (the 9.16 canonical source of truth).
func (h *OIDCConfigHandler) buildProviderViews(merged map[string]*config.MergedProvider) []config.ProviderInitView {
	all := h.deps.OAuth.AllProviders()
	initByID := make(map[string]bool, len(all))
	for _, s := range all {
		initByID[s.ID] = s.InitOK
	}

	out := make([]config.ProviderInitView, 0, len(h.deps.EnvRegistry))
	for id := range h.deps.EnvRegistry {
		enabled := true
		if m, ok := merged[id]; ok {
			enabled = m.MergedEnabled()
		}
		out = append(out, config.ProviderInitView{
			ID:         id,
			Configured: true,
			Enabled:    enabled,
			InitOK:     initByID[id],
		})
	}
	return out
}

// buildStatusProviders renders the provider list for the /status
// response. Combines registry metadata (display name) with the
// OAuth-observed InitOK/Err and the merged enabled flag. Sorted by
// ID for deterministic output.
func (h *OIDCConfigHandler) buildStatusProviders(merged map[string]*config.MergedProvider) []statusProvider {
	all := h.deps.OAuth.AllProviders()
	out := make([]statusProvider, 0, len(h.deps.EnvRegistry))

	byID := make(map[string]*auth.ProviderState, len(all))
	for _, s := range all {
		byID[s.ID] = s
	}

	ids := h.deps.EnvRegistry.IDs()
	for _, id := range ids {
		p := h.deps.EnvRegistry[id]
		enabled := true
		if m, ok := merged[id]; ok {
			enabled = m.MergedEnabled()
		}
		sp := statusProvider{
			ID:          id,
			DisplayName: p.DisplayName,
			Configured:  true,
			Enabled:     enabled,
		}
		if h.deps.OAuth != nil && h.deps.OAuth.RedirectBase != "" {
			sp.CallbackURL = strings.TrimRight(h.deps.OAuth.RedirectBase, "/") + "/v1/auth/oidc/" + id + "/callback"
		}
		if state := byID[id]; state != nil {
			sp.InitOK = state.InitOK
			if state.Err != nil {
				sp.Error = state.Err.Error()
			}
		}
		out = append(out, sp)
	}
	return out
}

// normalizeEnabledSet returns the set of env-known provider IDs the
// caller asked to enable. Unknown IDs are silently dropped; case
// and whitespace are normalized so "Google " works the same as
// "google". The returned map is complete across the env registry —
// absent IDs get false.
func normalizeEnabledSet(registry config.ProviderRegistry, enabled []string) map[string]bool {
	out := make(map[string]bool, len(registry))
	for id := range registry {
		out[id] = false
	}
	for _, id := range enabled {
		id = strings.ToLower(strings.TrimSpace(id))
		if _, known := registry[id]; !known {
			continue
		}
		out[id] = true
	}
	return out
}

// isLoopbackAddr reports whether addr (in host:port form, as supplied
// by net/http's RemoteAddr) refers to a loopback interface. We accept
// 127.0.0.0/8, ::1, and the literal "localhost" for belt-and-braces.
func isLoopbackAddr(addr string) bool {
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
