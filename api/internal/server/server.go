package server

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/cors"

	"github.com/moduleforge/mod-users/api/internal/config"
)

// New builds an http.Server with a chi router, base middleware, and CORS.
// Callers mount route groups on the returned Router before starting.
//
// On an authorization host, CORS from the registered client origins
// (mod_users.app_client_origins) is allowed on the token, handoff and session
// routes when cfg carries a client-origin lookup: install it with
// cfg.SetClientOriginLookup(NewClientOriginLookup(pool)) before calling New.
// The module manifest's clientOriginLookup hook does this in every generated
// composition root.
func New(cfg *config.Config) (*http.Server, *chi.Mux) {
	r := chi.NewRouter()

	// Base middleware stack (order matters).
	//
	// DO NOT insert chi/middleware.RealIP or any other X-Forwarded-For
	// rewriter in this base stack. The /v1/oidc-config/setup-token
	// endpoint relies on r.RemoteAddr being the peer's real address for
	// loopback-only access control; an XFF-aware middleware upstream of
	// that handler would let any external client spoof loopback by
	// setting a header. If per-route XFF trust is ever needed, scope it
	// to the specific route group that requires it — never the base.
	r.Use(RequestID)
	r.Use(Recoverer)
	r.Use(AccessLog)

	// CORS — default deny. See corsOptions for the static policy and
	// corsMiddleware for the registered client origins of an authorization
	// host.
	if mw := corsMiddleware(cfg); mw != nil {
		r.Use(mw)
	}

	srv := &http.Server{
		Addr:    cfg.Server.Addr,
		Handler: r,
	}

	return srv, r
}

// corsOptions derives the CORS policy from cfg. ok is false when no CORS
// middleware should be installed at all, so cross-origin requests receive no
// CORS headers and browsers block them.
//
//   - Explicit allow-list (no "*"): the listed origins are echoed back and
//     credentials are allowed (see the AllowCredentials line below).
//   - Empty CORS_ORIGINS in DeployModeLocal: a documented dev convenience,
//     allow-all ("*") WITHOUT credentials.
//   - Empty CORS_ORIGINS in any other mode: deny (ok == false).
//   - Any entry containing "*" outside DeployModeLocal (the bare token or a
//     pattern such as "https://*.example.com"): go-chi/cors would treat it as
//     a prefix/suffix pattern, so config.Load rejects it at startup; if a
//     hand-built Config reaches here anyway, fail closed (deny). In local mode
//     "*" is honored without credentials.
//
// The wildcard is never combined with credentials.
func corsOptions(cfg *config.Config) (cors.Options, bool) {
	origins := parseOrigins(cfg.Server.CORSOrigins)
	local := cfg.DeployMode == config.DeployModeLocal

	wildcard := len(origins) == 0 && local
	for _, o := range origins {
		if o == "*" {
			wildcard = true
		} else if strings.Contains(o, "*") && !local {
			// Pattern entry: never reach go-chi/cors pattern matching with credentials.
			return cors.Options{}, false
		}
	}
	if len(origins) == 0 && !local {
		return cors.Options{}, false
	}
	if wildcard && !local {
		return cors.Options{}, false
	}
	if wildcard {
		origins = []string{"*"}
	}

	return cors.Options{
		AllowedOrigins: origins,
		// PATCH is listed because the API serves PATCH routes; without it a
		// cross-origin preflight for them is rejected and browsers block the call.
		AllowedMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		// The retired step-up header is deliberately absent: no route reads it
		// (step-up rides on the Bearer token), so advertising it would only
		// widen the preflight surface.
		// X-Setup-Token is listed because POST /v1/bootstrap and the /v1/oidc-config
		// writes carry it; without it the browser preflight for those calls fails,
		// which implies a cross-origin setup client could never complete them.
		AllowedHeaders: []string{"Accept", "Authorization", "Content-Type", "X-App", "X-Request-ID", "X-Setup-Token"},
		// Retry-After is exposed so a cross-origin client can read the delay on
		// a 429 rate_limited response.
		ExposedHeaders: []string{"X-Request-ID", "Retry-After"},
		// Credentials stay allowed for an explicit allow-list and off for the
		// wildcard. The API authenticates with bearer tokens; the consumers of
		// credentialed CORS are the two OIDC start POSTs, which send
		// credentials: 'include' for the oidc_state cookie and are cross-origin
		// only when a deployment serves its GUI and API from different
		// origins. The host session cookie needs no CORS at all (the host GUI
		// is same-origin with the host API). This line is the static policy
		// only: with the client-origin lookup installed a registered client
		// origin never reaches it, and the dynamic
		// client-origin policy (clientOriginCORSOptions) always sets
		// AllowCredentials: false, so no Access-Control-Allow-Credentials is
		// ever sent to a registered client origin.
		AllowCredentials: !wildcard,
		MaxAge:           300,
	}, true
}

func parseOrigins(raw string) []string {
	if raw == "" {
		return nil
	}
	var out []string
	for _, o := range strings.Split(raw, ",") {
		o = strings.TrimSpace(o)
		if o != "" {
			out = append(out, o)
		}
	}
	return out
}
