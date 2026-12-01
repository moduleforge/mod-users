// Package server is the public facade for users-module HTTP server construction.
// It re-exports the server constructor from internal/server.
package server

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/moduleforge/mod-users/api/config"
	inner "github.com/moduleforge/mod-users/api/internal/server"
)

// New constructs an *http.Server and a *chi.Mux from the provided configuration.
// On an authorization host, CORS from the registered client origins is
// allowed on the token, handoff and session routes when cfg carries a
// client-origin lookup (cfg.SetClientOriginLookup(NewClientOriginLookup(pool)),
// installed before New).
func New(cfg *config.Config) (*http.Server, *chi.Mux) {
	return inner.New(cfg)
}

// NewClientOriginLookup returns the client-origin lookup of the dynamic CORS
// policy over pool (an indexed probe of mod_users.app_client_origins per
// cross-origin request, uncached). The module manifest's clientOriginLookup
// hook passes it to cfg.SetClientOriginLookup in the generated composition
// root.
func NewClientOriginLookup(pool *pgxpool.Pool) config.ClientOriginLookup {
	return inner.NewClientOriginLookup(pool)
}
