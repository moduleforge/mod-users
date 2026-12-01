package config

import (
	"net/url"
	"regexp"
	"strings"
)

// authorizePath is the path of the host GUI's authorize page. A host serves
// its GUI and its API from one origin, so the authorize URL is the host origin
// plus this path.
const authorizePath = "/auth/authorize"

// RemoteHost describes the authorization host a client app (a managed app)
// delegates sign-in to. Its fields are the members of the remote answer of
// GET /v1/auth/host.
type RemoteHost struct {
	// APIBaseURL is the host's origin, the base of every session call the
	// client app's SPA makes against the host.
	APIBaseURL string
	// AuthorizeURL is the host GUI's authorize page. Its origin equals
	// APIBaseURL's, because the host serves its GUI and API from one origin.
	AuthorizeURL string
	// ClientID is this app's own slug (the app's default audience), the
	// client_id the host knows the app by.
	ClientID string
}

// RemoteHost returns the authorization host this deployment delegates to, or
// nil when the deployment is its own host (local host mode). It is the only
// place the host-mode setting is interpreted: no other code branches on the
// setting's raw value. The result is a copy the caller may keep.
func (a AuthConfig) RemoteHost() *RemoteHost {
	if a.remote == nil {
		return nil
	}
	r := *a.remote
	return &r
}

// loadRemoteHost parses the host-mode setting. An empty value selects local
// host mode (nil, no problems). A set value is validated and returned as a
// RemoteHost whose ClientID is clientID. Problem messages are fixed strings
// that never echo the raw value.
func loadRemoteHost(raw string, mode DeployMode, clientID string) (*RemoteHost, []string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	origin, problem := parseHostOrigin(raw, mode)
	if problem != "" {
		return nil, []string{"AUTH_HOST_URL: " + problem}
	}
	return &RemoteHost{
		APIBaseURL:   origin,
		AuthorizeURL: origin + authorizePath,
		ClientID:     clientID,
	}, nil
}

// parseHostOrigin validates raw as the origin of an authorization host and
// returns it normalized (lowercase scheme and host, no trailing slash). It
// accepts an absolute https origin; plain http only for localhost, a
// *.localhost name or 127.0.0.1, or when mode is DeployModeLocal. A user
// info, query, fragment or any path beyond "/" is refused.
func parseHostOrigin(raw string, mode DeployMode) (origin, problem string) {
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Opaque != "" {
		return "", "must be an absolute https origin"
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if (scheme != "https" && scheme != "http") || host == "" {
		return "", "must be an absolute https origin"
	}
	if u.User != nil {
		return "", "must not carry user information"
	}
	if strings.HasSuffix(u.Host, ":") {
		return "", "must not carry an empty port"
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return "", "must not carry a query or fragment"
	}
	if u.Path != "" && u.Path != "/" {
		return "", "must be an origin without a path"
	}
	if scheme == "http" && mode != DeployModeLocal && !isLoopbackHost(host) {
		return "", "must use https (plain http is allowed only for localhost, a *.localhost name, 127.0.0.1, or DEPLOY_MODE=local)"
	}
	return scheme + "://" + strings.ToLower(u.Host), ""
}

// clientOriginFormat is the shape mod_users.app_client_origins accepts (the
// app_client_origins_origin_format CHECK): a bare lowercase https origin, or an
// http origin on localhost, a *.localhost name or 127.0.0.1.
var clientOriginFormat = regexp.MustCompile(
	`^https://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$` +
		`|^http://(([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)*localhost|127\.0\.0\.1)(:[0-9]{1,5})?$`)

// ParseClientOrigin validates raw as the browser origin of a client app and
// returns it normalized: trimmed like a CORS_ORIGINS entry, parsed by the same
// origin parser as AUTH_HOST_URL (an absolute https origin, plain http only for
// localhost, a *.localhost name or 127.0.0.1; no user information, path, query
// or fragment), lowercased, and then held to the registry's schema format. The
// problem message is a fixed string that never echoes raw.
func ParseClientOrigin(raw string) (origin, problem string) {
	// DeployModeServerless is any production-like mode: plain http is accepted
	// only for the loopback names.
	origin, problem = parseHostOrigin(strings.TrimSpace(raw), DeployModeServerless)
	if problem != "" {
		return "", problem
	}
	if !clientOriginFormat.MatchString(origin) {
		return "", "must be a bare lowercase scheme://host[:port] origin"
	}
	return origin, ""
}

// isLoopbackHost reports whether host (lowercase, without a port) is a name
// a browser treats as a secure local context: localhost, a *.localhost name
// or the IPv4 loopback address 127.0.0.1.
func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || strings.HasSuffix(host, ".localhost")
}

// validateRemoteHost reports the problems of a remote host mode
// configuration: a client app accepts only its own audience, names itself
// with a slug of its own, and verifies tokens the host signs with keys it is
// given. It returns nil in local host mode.
func validateRemoteHost(cfg *Config, parseErrors []string) []string {
	if cfg.Auth.remote == nil {
		return nil
	}
	var problems []string
	own := cfg.Auth.DefaultAudience

	switch own {
	case "":
		// Reported as a missing required variable.
	case DefaultAudience:
		problems = append(problems,
			"AUTH_DEFAULT_AUDIENCE: must be set to this app's own slug when AUTH_HOST_URL is set "+
				"(it is the client_id of host discovery); the module default \""+DefaultAudience+"\" is not accepted")
	}

	accepted := cfg.Auth.AcceptedAudiences
	switch {
	case len(accepted) == 0:
		problems = append(problems,
			"AUTH_ACCEPTED_AUDIENCES: must name this app's own audience (AUTH_DEFAULT_AUDIENCE) when AUTH_HOST_URL is set")
	case own != "":
		hasOwn, hasOther := false, false
		for _, a := range accepted {
			if a == own {
				hasOwn = true
			} else {
				hasOther = true
			}
		}
		if !hasOwn {
			problems = append(problems,
				"AUTH_ACCEPTED_AUDIENCES: must contain this app's own audience (AUTH_DEFAULT_AUDIENCE) when AUTH_HOST_URL is set")
		}
		if hasOther {
			problems = append(problems,
				"AUTH_ACCEPTED_AUDIENCES: must name only this app's own audience (AUTH_DEFAULT_AUDIENCE) when AUTH_HOST_URL is set; "+
					"a client app accepts no other audience")
		}
	}

	if cfg.LocalAuth.VerifyOnly && len(cfg.LocalAuth.JWTVerifyPublicKeys) == 0 && !hasPrefixed(parseErrors, "JWT_VERIFY_PUBLIC_KEYS:") {
		problems = append(problems,
			"JWT_VERIFY_PUBLIC_KEYS: required when AUTH_HOST_URL is set and JWT_SIGNING_KEY is not "+
				"(a client app verifies tokens the host signs)")
	}
	return problems
}

// hasPrefixed reports whether any message in problems starts with prefix.
func hasPrefixed(problems []string, prefix string) bool {
	for _, p := range problems {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}
