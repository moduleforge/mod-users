package config_test

import (
	"strings"
	"testing"

	"github.com/moduleforge/mod-users/api/internal/config"
)

// remoteEnv is a valid remote host mode configuration that holds no signing
// key: the app's own slug is its default and only accepted audience, and the
// host's public key arrives through JWT_VERIFY_PUBLIC_KEYS. The unreachable
// DB_URL proves that Load opens no connection to bootstrap a signing key.
func remoteEnv(t *testing.T) map[string]string {
	t.Helper()
	_, pemStr := genPublicPEM(t)
	return map[string]string{
		"AUTH_HOST_URL":           "https://host.example.com",
		"AUTH_DEFAULT_AUDIENCE":   "app-todo",
		"AUTH_ACCEPTED_AUDIENCES": "app-todo",
		"JWT_SIGNING_KEY":         "",
		"JWT_VERIFY_PUBLIC_KEYS":  pemStr,
		"DEPLOY_MODE":             "k8s",
		"DB_URL":                  "postgres://user:pass@127.0.0.1:1/users",
	}
}

func with(base map[string]string, overrides map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(overrides))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range overrides {
		out[k] = v
	}
	return out
}

func TestRemoteHostAccessor(t *testing.T) {
	t.Run("unset is local host mode", func(t *testing.T) {
		cfg, err := loadWith(t, nil)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if got := cfg.Auth.RemoteHost(); got != nil {
			t.Fatalf("RemoteHost() = %+v, want nil", got)
		}
		if cfg.LocalAuth.VerifyOnly {
			t.Error("VerifyOnly is true in local host mode")
		}
	})

	t.Run("blank is local host mode", func(t *testing.T) {
		cfg, err := loadWith(t, map[string]string{"AUTH_HOST_URL": "   "})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.Auth.RemoteHost() != nil {
			t.Fatal("a blank host URL selected remote host mode")
		}
	})

	t.Run("valid remote configuration", func(t *testing.T) {
		cfg, err := loadWith(t, remoteEnv(t))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		got := cfg.Auth.RemoteHost()
		if got == nil {
			t.Fatal("RemoteHost() = nil, want a remote host")
		}
		want := config.RemoteHost{
			APIBaseURL:   "https://host.example.com",
			AuthorizeURL: "https://host.example.com/auth/authorize",
			ClientID:     "app-todo",
		}
		if *got != want {
			t.Errorf("RemoteHost() = %+v, want %+v", *got, want)
		}
		if !cfg.LocalAuth.VerifyOnly || cfg.LocalAuth.JWTSigningKey != nil {
			t.Errorf("want verify-only with no signing key, got VerifyOnly=%v key-set=%v",
				cfg.LocalAuth.VerifyOnly, cfg.LocalAuth.JWTSigningKey != nil)
		}
	})

	t.Run("the accessor returns a copy", func(t *testing.T) {
		cfg, err := loadWith(t, remoteEnv(t))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		cfg.Auth.RemoteHost().ClientID = "tampered"
		if got := cfg.Auth.RemoteHost().ClientID; got != "app-todo" {
			t.Errorf("ClientID = %q after a caller mutated a returned copy", got)
		}
	})
}

func TestRemoteHostURL(t *testing.T) {
	cases := []struct {
		name, url, mode string
		wantBase        string
		wantErr         bool
	}{
		{"https origin", "https://host.example.com", "k8s", "https://host.example.com", false},
		{"trailing slash is dropped", "https://host.example.com/", "k8s", "https://host.example.com", false},
		{"surrounding space and case are normalized", "  HTTPS://Host.Example.COM  ", "k8s", "https://host.example.com", false},
		{"explicit port", "https://host.example.com:8443", "k8s", "https://host.example.com:8443", false},
		{"http localhost outside local mode", "http://localhost:3200", "k8s", "http://localhost:3200", false},
		{"http *.localhost outside local mode", "http://mfmanager.localhost", "k8s", "http://mfmanager.localhost", false},
		{"http 127.0.0.1 outside local mode", "http://127.0.0.1:3200", "serverless", "http://127.0.0.1:3200", false},
		{"http any host in local mode", "http://host.internal:3200", "local", "http://host.internal:3200", false},
		{"http remote host outside local mode", "http://host.example.com", "k8s", "", true},
		{"http remote host in container-host mode", "http://host.example.com", "container-host", "", true},
		{"unsupported scheme", "ftp://host.example.com", "local", "", true},
		{"no scheme", "host.example.com", "local", "", true},
		{"scheme only", "https://", "local", "", true},
		{"relative path", "/auth", "local", "", true},
		{"opaque", "mailto:a@example.com", "local", "", true},
		{"path", "https://host.example.com/manage", "k8s", "", true},
		{"query", "https://host.example.com?x=1", "k8s", "", true},
		{"empty query marker", "https://host.example.com/?", "k8s", "", true},
		{"fragment", "https://host.example.com#frag", "k8s", "", true},
		{"user info", "https://user:pw@host.example.com", "k8s", "", true},
		{"empty port", "https://host.example.com:", "k8s", "", true},
		{"space in host", "https://host example.com", "k8s", "", true},
		{"embedded control character", "https://host.exa\nmple.com", "k8s", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadWith(t, with(remoteEnv(t), map[string]string{"AUTH_HOST_URL": tc.url, "DEPLOY_MODE": tc.mode}))
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "AUTH_HOST_URL") {
					t.Fatalf("want an AUTH_HOST_URL error, got %v", err)
				}
				if strings.Contains(err.Error(), "host.exa") || strings.Contains(err.Error(), "user:pw") {
					t.Errorf("the error echoes the raw value: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			got := cfg.Auth.RemoteHost()
			if got.APIBaseURL != tc.wantBase || got.AuthorizeURL != tc.wantBase+"/auth/authorize" {
				t.Errorf("RemoteHost() = %+v, want base %q", *got, tc.wantBase)
			}
		})
	}
}

func TestRemoteHostRefusals(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]string
		want      []string
		notWant   []string
	}{
		{
			name:      "accepted audiences empty",
			overrides: map[string]string{"AUTH_ACCEPTED_AUDIENCES": ""},
			want:      []string{"AUTH_ACCEPTED_AUDIENCES"},
		},
		{
			name:      "accepted audiences omit the own audience",
			overrides: map[string]string{"AUTH_ACCEPTED_AUDIENCES": "other-app"},
			want:      []string{"AUTH_ACCEPTED_AUDIENCES: must contain", "AUTH_ACCEPTED_AUDIENCES: must name only"},
		},
		{
			name:      "accepted audiences add another audience",
			overrides: map[string]string{"AUTH_ACCEPTED_AUDIENCES": "app-todo, other-app"},
			want:      []string{"AUTH_ACCEPTED_AUDIENCES: must name only"},
			notWant:   []string{"AUTH_ACCEPTED_AUDIENCES: must contain"},
		},
		{
			name:      "accepted audiences add the module default",
			overrides: map[string]string{"AUTH_ACCEPTED_AUDIENCES": "app-todo,mod-users"},
			want:      []string{"AUTH_ACCEPTED_AUDIENCES: must name only"},
		},
		{
			name:      "default audience is the module default",
			overrides: map[string]string{"AUTH_DEFAULT_AUDIENCE": "mod-users", "AUTH_ACCEPTED_AUDIENCES": "mod-users"},
			want:      []string{"AUTH_DEFAULT_AUDIENCE"},
			notWant:   []string{"AUTH_ACCEPTED_AUDIENCES"},
		},
		{
			name:      "default audience unset",
			overrides: map[string]string{"AUTH_DEFAULT_AUDIENCE": "", "AUTH_ACCEPTED_AUDIENCES": "mod-users"},
			want:      []string{"AUTH_DEFAULT_AUDIENCE"},
		},
		{
			name:      "no verification key and no signing key",
			overrides: map[string]string{"JWT_VERIFY_PUBLIC_KEYS": ""},
			want:      []string{"JWT_VERIFY_PUBLIC_KEYS: required"},
		},
		{
			name:      "an invalid verification key is reported once",
			overrides: map[string]string{"JWT_VERIFY_PUBLIC_KEYS": "not a key"},
			want:      []string{"JWT_VERIFY_PUBLIC_KEYS: must be a PKIX PEM block"},
			notWant:   []string{"JWT_VERIFY_PUBLIC_KEYS: required"},
		},
		{
			name:      "every problem is reported together",
			overrides: map[string]string{"AUTH_DEFAULT_AUDIENCE": "mod-users", "AUTH_ACCEPTED_AUDIENCES": "", "JWT_VERIFY_PUBLIC_KEYS": ""},
			want:      []string{"AUTH_DEFAULT_AUDIENCE", "AUTH_ACCEPTED_AUDIENCES", "JWT_VERIFY_PUBLIC_KEYS"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadWith(t, with(remoteEnv(t), tc.overrides))
			if err == nil {
				t.Fatal("Load accepted an invalid remote host configuration")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
			for _, w := range tc.notWant {
				if strings.Contains(err.Error(), w) {
					t.Errorf("error %q contains %q", err, w)
				}
			}
		})
	}
}

func TestRemoteHostKeepsASuppliedSigningKey(t *testing.T) {
	_, pemStr := genEd25519PEM(t)
	cfg, err := loadWith(t, with(remoteEnv(t), map[string]string{
		"JWT_SIGNING_KEY":        pemStr,
		"JWT_VERIFY_PUBLIC_KEYS": "",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.LocalAuth.VerifyOnly || cfg.LocalAuth.JWTSigningKey == nil {
		t.Errorf("a supplied signing key must be kept: VerifyOnly=%v key-set=%v",
			cfg.LocalAuth.VerifyOnly, cfg.LocalAuth.JWTSigningKey != nil)
	}
}

func TestRemoteHostInvalidSigningKeyStillFails(t *testing.T) {
	_, err := loadWith(t, with(remoteEnv(t), map[string]string{"JWT_SIGNING_KEY": "garbage"}))
	if err == nil || !strings.Contains(err.Error(), "JWT_SIGNING_KEY") {
		t.Fatalf("want a JWT_SIGNING_KEY error, got %v", err)
	}
}

func TestLocalHostModeNeedsASigningKey(t *testing.T) {
	// Without a host URL a missing signing key is still a startup failure
	// (here the bootstrap cannot reach the database).
	_, err := loadWith(t, map[string]string{
		"JWT_SIGNING_KEY": "",
		"DB_URL":          "postgres://user:pass@127.0.0.1:1/users",
	})
	if err == nil || !strings.Contains(err.Error(), "JWT_SIGNING_KEY") {
		t.Fatalf("want a JWT_SIGNING_KEY error in local host mode, got %v", err)
	}
}

func TestParseClientOrigin(t *testing.T) {
	t.Parallel()
	ok := map[string]string{
		"https://app.example.com":      "https://app.example.com",
		" https://App.Example.COM/ ":   "https://app.example.com",
		"https://app.example.com:8443": "https://app.example.com:8443",
		"http://localhost:5173":        "http://localhost:5173",
		"http://todo.localhost":        "http://todo.localhost",
		"http://a.b.localhost:3000":    "http://a.b.localhost:3000",
		"http://127.0.0.1:8080":        "http://127.0.0.1:8080",
	}
	for in, want := range ok {
		got, problem := config.ParseClientOrigin(in)
		if problem != "" || got != want {
			t.Errorf("ParseClientOrigin(%q) = %q, %q; want %q", in, got, problem, want)
		}
	}
	for _, in := range []string{
		"", "app.example.com", "ftp://app.example.com", "http://app.example.com",
		"https://app.example.com/path", "https://app.example.com?x=1", "https://app.example.com#f",
		"https://user@app.example.com", "https://*.example.com", "https://app_x.example.com",
		"https://[::1]:443", "https://app.example.com:", "javascript:alert(1)", "https://-bad.example.com",
	} {
		if got, problem := config.ParseClientOrigin(in); problem == "" {
			t.Errorf("ParseClientOrigin(%q) = %q, want a problem", in, got)
		} else if strings.Contains(problem, in) && in != "" {
			t.Errorf("problem %q echoes the input", problem)
		}
	}
}
