package server

import (
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/cors"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/moduleforge/mod-users/api/internal/config"
	usersdb "github.com/moduleforge/mod-users/model/db"
)

// maxClientOriginLen bounds an Origin header value the dynamic CORS policy
// looks up; a longer value is never a registered origin.
const maxClientOriginLen = 2048

// NewClientOriginLookup returns the client-origin lookup of the dynamic CORS
// policy over pool: one indexed probe of mod_users.app_client_origins
// (app_client_origins_origin_idx), joined to the owning app's entity so an
// archived app's origin is not registered. It runs once per lookup, uncached,
// so a registration, removal or archive takes effect on the next request. The
// composition root installs it with config.Config.SetClientOriginLookup before
// calling New. A nil pool yields a nil lookup (the dynamic policy stays off).
func NewClientOriginLookup(pool *pgxpool.Pool) config.ClientOriginLookup {
	if pool == nil {
		return nil
	}
	q := usersdb.New(pool)
	return q.AppClientOriginExists
}

// clientOriginRoute reports whether path is one of the routes a registered
// client origin may call cross-origin: POST /v1/auth/token, POST
// /v1/auth/handoff, and the session routes (/v1/session and below) except
// POST /v1/session/authorize, which is same-origin only.
func clientOriginRoute(path string) bool {
	switch path {
	case "/v1/auth/token", "/v1/auth/handoff", "/v1/session", "/v1/session/":
		return true
	case "/v1/session/authorize":
		return false
	}
	return strings.HasPrefix(path, "/v1/session/") && !strings.HasPrefix(path, "/v1/session/authorize/")
}

// clientOriginCORSOptions is the dynamic CORS policy of a registered client
// origin on the client-origin routes: that exact origin, the methods and
// request headers those routes use, and never credentials. A client SPA
// sends its bearer token in the Authorization header with
// credentials: 'omit', so it needs no cookie and no
// Access-Control-Allow-Credentials. Retry-After is exposed so the client SPA
// can read the delay of a 429 rate_limited on the token and handoff routes.
// The allow-list itself is the registry:
// the middleware routes a request here only after the lookup found its
// origin, so the origin function admits every origin it is given.
func clientOriginCORSOptions() cors.Options {
	return cors.Options{
		AllowOriginFunc:  func(*http.Request, string) bool { return true },
		AllowedMethods:   []string{http.MethodGet, http.MethodPost, http.MethodOptions},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-Request-ID"},
		ExposedHeaders:   []string{"Retry-After", "X-Request-ID"},
		AllowCredentials: false,
		MaxAge:           300,
	}
}

// candidateClientOrigin reports whether origin can be a registered client
// origin at all: a bare lowercase scheme://host[:port] origin in the
// registry's format. Anything else (the literal "null", an uppercase or
// path-carrying value, an oversized header) is never looked up.
func candidateClientOrigin(origin string) bool {
	if len(origin) > maxClientOriginLen {
		return false
	}
	normalized, problem := config.ParseClientOrigin(origin)
	return problem == "" && normalized == origin
}

// corsMiddleware returns the server's CORS middleware, or nil when no CORS
// headers are ever sent (no static policy and no dynamic policy).
//
// The static policy (corsOptions, from CORS_ORIGINS and DEPLOY_MODE) applies
// to every request whose origin is not a registered client origin. With a
// client-origin lookup installed (an authorization host; see
// config.Config.ClientOriginLookup), a request whose Origin is a registered
// client origin instead gets:
//
//   - on the client-origin routes (clientOriginRoute), the dynamic policy:
//     that exact origin, no credentials, Vary: Origin, preflight answered;
//   - on every other route, no CORS headers at all, even when the static
//     policy would have allowed the origin.
//
// The registry is consulted only when its answer changes the outcome: for a
// cross-origin request (an Origin header and no Sec-Fetch-Site: same-origin)
// on a client-origin route, or on another route whose origin the static
// policy allows. A lookup failure is logged and the request is served with
// no CORS headers (fail closed).
func corsMiddleware(cfg *config.Config) func(http.Handler) http.Handler {
	staticOpts, staticOK := corsOptions(cfg)
	lookup := cfg.ClientOriginLookup()
	if lookup == nil {
		if !staticOK {
			return nil
		}
		return cors.Handler(staticOpts)
	}
	staticAllows := staticOriginMatcher(staticOpts, staticOK)
	dynamic := cors.New(clientOriginCORSOptions())

	return func(next http.Handler) http.Handler {
		static := next
		if staticOK {
			static = cors.Handler(staticOpts)(next)
		}
		dynamicNext := dynamic.Handler(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin == "" || r.Header.Get("Sec-Fetch-Site") == "same-origin" {
				// Same-origin requests need no CORS headers.
				static.ServeHTTP(w, r)
				return
			}
			routed := clientOriginRoute(r.URL.Path)
			if (!routed && !staticAllows(origin)) || !candidateClientOrigin(origin) {
				static.ServeHTTP(w, r)
				return
			}
			registered, err := lookup(r.Context(), origin)
			if err != nil {
				slog.WarnContext(r.Context(), "client origin lookup failed; serving without CORS headers", "error", err)
				w.Header().Add("Vary", "Origin")
				next.ServeHTTP(w, r)
				return
			}
			switch {
			case !registered:
				static.ServeHTTP(w, r)
			case routed:
				dynamicNext.ServeHTTP(w, r)
			default:
				w.Header().Add("Vary", "Origin")
				next.ServeHTTP(w, r)
			}
		})
	}
}

// staticOriginMatcher reports whether the static policy may allow an origin:
// the wildcard (or a local-mode pattern entry) allows every origin, an
// explicit list allows its members (case-insensitively, as the CORS library
// matches them).
func staticOriginMatcher(opts cors.Options, ok bool) func(string) bool {
	if !ok {
		return func(string) bool { return false }
	}
	allowed := make(map[string]struct{}, len(opts.AllowedOrigins))
	for _, o := range opts.AllowedOrigins {
		if strings.Contains(o, "*") {
			// The wildcard, or a local-mode pattern entry: treat every
			// origin as possibly allowed.
			return func(string) bool { return true }
		}
		allowed[strings.ToLower(o)] = struct{}{}
	}
	return func(origin string) bool {
		_, hit := allowed[strings.ToLower(origin)]
		return hit
	}
}
