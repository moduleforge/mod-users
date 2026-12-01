package config

import "context"

// ClientOriginLookup reports whether origin is a registered browser origin of
// a client app (a row of mod_users.app_client_origins). An authorization host
// allows CORS from exactly those origins on the token, handoff and session
// routes. origin is compared exactly; the registry holds normalized origins.
type ClientOriginLookup func(ctx context.Context, origin string) (bool, error)

// SetClientOriginLookup installs the client-origin lookup the HTTP server's
// dynamic CORS policy uses. The composition root calls it once at startup,
// before the server is built (server.New reads it); without it the server
// applies only the static CORS_ORIGINS policy. A client app (remote host mode)
// ignores it: the dynamic policy belongs to the authorization host.
func (c *Config) SetClientOriginLookup(fn ClientOriginLookup) {
	c.clientOrigins = fn
}

// ClientOriginLookup returns the lookup installed by SetClientOriginLookup,
// or nil when the dynamic CORS policy is off: none was installed, or the
// deployment is a client app (remote host mode).
func (c *Config) ClientOriginLookup() ClientOriginLookup {
	if c == nil || c.Auth.RemoteHost() != nil {
		return nil
	}
	return c.clientOrigins
}
