package config_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/moduleforge/mod-users/api/internal/config"
)

// testSigningKeyPEM is a throwaway Ed25519 key generated per test run, so
// Load never needs the database to bootstrap a signing key. No key material
// is checked in.
var testSigningKeyPEM = func() string {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}()

// requiredEnv is a complete set of required environment variables with valid
// values that exercise the local-auth-only happy path. Tests derive from this
// by adding provider keys or clearing specific fields.
var requiredEnv = map[string]string{
	"DB_URL":          "postgres://user:pass@localhost:5432/users",
	"JWT_SIGNING_KEY": testSigningKeyPEM,
	"JWT_SECRET":      "supersecretkey",
	"SMTP_HOST":       "smtp.example.com",
	"SMTP_PORT":       "1025",
	"SMTP_FROM":       "no-reply@example.com",
	"DEPLOY_MODE":     "local",
}

// setEnv applies the given map to the process environment. t.Setenv handles
// cleanup automatically on test completion.
func setEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for k, v := range env {
		t.Setenv(k, v)
	}
}

// clearProviderEnv wipes AUTH_PROVIDERS and any AUTH_PROVIDER_*_CLIENT_ID keys
// so auto-discovery does not pick up state leaked from the parent process.
// t.Setenv restores the originals when the test finishes.
func clearProviderEnv(t *testing.T) {
	t.Helper()
	t.Setenv("AUTH_PROVIDERS", "")
	// Clear commonly-set provider envs. Tests that need specific providers
	// will set them explicitly after this call.
	providerKeys := []string{
		"AUTH_PROVIDER_GOOGLE_CLIENT_ID",
		"AUTH_PROVIDER_GOOGLE_CLIENT_SECRET",
		"AUTH_PROVIDER_MICROSOFT_CLIENT_ID",
		"AUTH_PROVIDER_MICROSOFT_CLIENT_SECRET",
		"AUTH_PROVIDER_AUTHELIA_CLIENT_ID",
		"AUTH_PROVIDER_AUTHELIA_CLIENT_SECRET",
		"AUTH_PROVIDER_AUTHELIA_ISSUER_URL",
		"AUTH_PROVIDER_AUTHELIA_CLAIM_STYLE",
	}
	for _, k := range providerKeys {
		t.Setenv(k, "")
	}
}

func TestLoad_CORSWildcardGuard(t *testing.T) {
	cases := []struct {
		mode, origins string
		wantErr       bool
	}{
		{"k8s", "*", true},
		{"serverless", "https://a.example, *", true},
		{"container-host", "*", true},
		{"k8s", "https://*", true},
		{"k8s", "http*", true},
		{"serverless", "https://*.example.com", true},
		{"container-host", "https://a.example,https://*.example.com", true},
		{"k8s", "https://a.example", false},
		{"k8s", "", false},
		{"local", "https://*.example.com", false},
		{"local", "*", false},
		{"local", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.mode+"/"+tc.origins, func(t *testing.T) {
			clearProviderEnv(t)
			setEnv(t, requiredEnv)
			t.Setenv("DEPLOY_MODE", tc.mode)
			t.Setenv("CORS_ORIGINS", tc.origins)
			_, err := config.Load()
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "CORS_ORIGINS") {
					t.Fatalf("want CORS_ORIGINS startup error, got %v", err)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestLoad(t *testing.T) {
	t.Run("all required fields set succeeds with zero providers", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}
		if cfg == nil {
			t.Fatal("expected non-nil config")
		}
		if cfg.DB.URL != requiredEnv["DB_URL"] {
			t.Errorf("DB.URL = %q, want %q", cfg.DB.URL, requiredEnv["DB_URL"])
		}
		if len(cfg.Providers) != 0 {
			t.Errorf("Providers = %v, want empty registry", cfg.Providers)
		}
		if cfg.LocalAuth.JWTSigningKey == nil {
			t.Error("LocalAuth.JWTSigningKey is nil")
		}
	})

	t.Run("missing required fields produces aggregated error", func(t *testing.T) {
		clearProviderEnv(t)
		for k := range requiredEnv {
			t.Setenv(k, "")
		}

		_, err := config.Load()
		if err == nil {
			t.Fatal("expected an error for missing required fields, got nil")
		}

		// Without providers, only the always-required fields must be listed.
		// SMTP is never in this unconditional-required set: a deployment
		// that never sends email may leave it entirely unset.
		required := []string{
			"DB_URL",
			"JWT_SIGNING_KEY",
		}
		for _, field := range required {
			if !strings.Contains(err.Error(), field) {
				t.Errorf("error should mention %q, got: %v", field, err)
			}
		}
		for _, field := range []string{"SMTP_HOST", "SMTP_PORT", "SMTP_FROM"} {
			if strings.Contains(err.Error(), field) {
				t.Errorf("error should NOT mention %q (SMTP is optional), got: %v", field, err)
			}
		}
	})

	t.Run("SMTP entirely unset still succeeds", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("SMTP_HOST", "")
		t.Setenv("SMTP_PORT", "")
		t.Setenv("SMTP_FROM", "")

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("expected no error with SMTP entirely unset, got: %v", err)
		}
		if cfg.SMTP.Host != "" || cfg.SMTP.Port != 0 || cfg.SMTP.From != "" {
			t.Errorf("expected zero-valued SMTP config, got: %+v", cfg.SMTP)
		}
	})

	t.Run("SMTP_HOST set without SMTP_PORT/SMTP_FROM fails", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("SMTP_PORT", "")
		t.Setenv("SMTP_FROM", "")

		_, err := config.Load()
		if err == nil {
			t.Fatal("expected an error for partially-configured SMTP, got nil")
		}
		for _, field := range []string{"SMTP_PORT", "SMTP_FROM"} {
			if !strings.Contains(err.Error(), field) {
				t.Errorf("error should mention %q, got: %v", field, err)
			}
		}
	})

	t.Run("enabled provider requires oauth redirect + frontend return URL", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("AUTH_PROVIDER_GOOGLE_CLIENT_ID", "google-client")
		t.Setenv("AUTH_PROVIDER_GOOGLE_CLIENT_SECRET", "google-secret")

		_, err := config.Load()
		if err == nil {
			t.Fatal("expected error when provider enabled without redirect URLs, got nil")
		}
		for _, field := range []string{"AUTH_FRONTEND_RETURN_URL", "AUTH_OAUTH_REDIRECT_BASE_URL"} {
			if !strings.Contains(err.Error(), field) {
				t.Errorf("error should mention %q, got: %v", field, err)
			}
		}
	})

	t.Run("enabled provider with redirect URLs succeeds", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("AUTH_PROVIDER_GOOGLE_CLIENT_ID", "google-client")
		t.Setenv("AUTH_PROVIDER_GOOGLE_CLIENT_SECRET", "google-secret")
		t.Setenv("AUTH_FRONTEND_RETURN_URL", "http://localhost:3000/auth/oidc/return")
		t.Setenv("AUTH_OAUTH_REDIRECT_BASE_URL", "http://localhost:8080")

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		p, ok := cfg.Providers["google"]
		if !ok {
			t.Fatalf("expected google provider, got %v", cfg.Providers)
		}
		if p.ClaimStyle != "google" {
			t.Errorf("ClaimStyle = %q, want %q (built-in default)", p.ClaimStyle, "google")
		}
		if p.DisplayName != "Google" {
			t.Errorf("DisplayName = %q, want %q", p.DisplayName, "Google")
		}
	})

	t.Run("serverless mode sets MaxConns=4", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("DEPLOY_MODE", "serverless")

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.DB.MaxConns != 4 {
			t.Errorf("DB.MaxConns = %d, want 4 for serverless", cfg.DB.MaxConns)
		}
	})

	t.Run("non-serverless mode sets MaxConns=20", func(t *testing.T) {
		for _, mode := range []string{"local", "k8s", "container-host"} {
			mode := mode
			t.Run(mode, func(t *testing.T) {
				clearProviderEnv(t)
				setEnv(t, requiredEnv)
				t.Setenv("DEPLOY_MODE", mode)

				cfg, err := config.Load()
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if cfg.DB.MaxConns != 20 {
					t.Errorf("DB.MaxConns = %d, want 20 for mode %q", cfg.DB.MaxConns, mode)
				}
			})
		}
	})

	// container-host names an unorchestrated container deployment: one host
	// running the stack under a container runtime, with no orchestrator. It
	// carries no relaxed defaults of its own, so the assertions here are that
	// it is accepted at all, that it round-trips verbatim onto Config (the
	// OTel deployment.environment attribute is set from this string), and
	// that it takes the non-serverless pool default.
	t.Run("container-host mode loads and carries no relaxed defaults", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("DEPLOY_MODE", "container-host")

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.DeployMode != config.DeployModeContainerHost {
			t.Errorf("DeployMode = %q, want %q", cfg.DeployMode, config.DeployModeContainerHost)
		}
		if cfg.DeployMode == config.DeployModeLocal {
			t.Error("container-host must not collapse onto local; the local-only relaxations key off this comparison")
		}
		if cfg.DB.MaxConns != 20 {
			t.Errorf("DB.MaxConns = %d, want 20 for container-host", cfg.DB.MaxConns)
		}
	})

	t.Run("explicit DB_MAX_CONNS overrides mode default", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("DEPLOY_MODE", "local")
		t.Setenv("DB_MAX_CONNS", "10")

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.DB.MaxConns != 10 {
			t.Errorf("DB.MaxConns = %d, want 10 (explicit override)", cfg.DB.MaxConns)
		}
	})

	t.Run("defaults are applied when optional env vars are absent", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if cfg.Server.Addr != ":8080" {
			t.Errorf("Server.Addr = %q, want %q", cfg.Server.Addr, ":8080")
		}
		if cfg.Server.ShutdownTimeout != 25*time.Second {
			t.Errorf("Server.ShutdownTimeout = %v, want 25s", cfg.Server.ShutdownTimeout)
		}
		if cfg.DB.MaxConnLifetime != 5*time.Minute {
			t.Errorf("DB.MaxConnLifetime = %v, want 5m", cfg.DB.MaxConnLifetime)
		}
		if cfg.DB.MaxConnIdleTime != 1*time.Minute {
			t.Errorf("DB.MaxConnIdleTime = %v, want 1m", cfg.DB.MaxConnIdleTime)
		}
		if cfg.LocalAuth.EmailCodeTTL != 5*time.Minute {
			t.Errorf("LocalAuth.EmailCodeTTL = %v, want 5m", cfg.LocalAuth.EmailCodeTTL)
		}
		if cfg.LocalAuth.PasswordResetTTL != 30*time.Minute {
			t.Errorf("LocalAuth.PasswordResetTTL = %v, want 30m", cfg.LocalAuth.PasswordResetTTL)
		}
		if cfg.LocalAuth.LocalIssuer != "users-module-local" {
			t.Errorf("LocalAuth.LocalIssuer = %q, want %q", cfg.LocalAuth.LocalIssuer, "users-module-local")
		}
		if cfg.OTel.ServiceName != "users-api" {
			t.Errorf("OTel.ServiceName = %q, want %q", cfg.OTel.ServiceName, "users-api")
		}
	})

	t.Run("explicit env override beats default", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("SERVER_ADDR", ":9090")
		t.Setenv("SERVER_SHUTDOWN_TIMEOUT", "10s")
		t.Setenv("OTEL_SERVICE_NAME", "my-custom-api")

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.Server.Addr != ":9090" {
			t.Errorf("Server.Addr = %q, want %q", cfg.Server.Addr, ":9090")
		}
		if cfg.Server.ShutdownTimeout != 10*time.Second {
			t.Errorf("Server.ShutdownTimeout = %v, want 10s", cfg.Server.ShutdownTimeout)
		}
		if cfg.OTel.ServiceName != "my-custom-api" {
			t.Errorf("OTel.ServiceName = %q, want %q", cfg.OTel.ServiceName, "my-custom-api")
		}
	})

	t.Run("malformed DB_MAX_CONNS produces validation error", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("DB_MAX_CONNS", "abc")

		_, err := config.Load()
		if err == nil {
			t.Fatal("expected an error for malformed DB_MAX_CONNS, got nil")
		}
		if !strings.Contains(err.Error(), "DB_MAX_CONNS") {
			t.Errorf("error should mention DB_MAX_CONNS, got: %v", err)
		}
		if !strings.Contains(err.Error(), "abc") {
			t.Errorf("error should include the bad value %q, got: %v", "abc", err)
		}
	})

	t.Run("malformed SERVER_SHUTDOWN_TIMEOUT produces validation error", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("SERVER_SHUTDOWN_TIMEOUT", "5 minutes")

		_, err := config.Load()
		if err == nil {
			t.Fatal("expected an error for malformed SERVER_SHUTDOWN_TIMEOUT, got nil")
		}
		if !strings.Contains(err.Error(), "SERVER_SHUTDOWN_TIMEOUT") {
			t.Errorf("error should mention SERVER_SHUTDOWN_TIMEOUT, got: %v", err)
		}
		if !strings.Contains(err.Error(), "5 minutes") {
			t.Errorf("error should include the bad value %q, got: %v", "5 minutes", err)
		}
	})

	// The fixture value is deliberately "docker-compose": it is the name the
	// unorchestrated-container mode was NOT given (that is "container-host"),
	// precisely because naming it "docker-compose" would have silently
	// inverted this test instead of failing it loudly. Leave it invalid.
	t.Run("MFAPP_DATABASE_URL takes precedence over DB_URL", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("MFAPP_DATABASE_URL", "postgres://user:pass@localhost:5432/mfapp-db")
		// requiredEnv already set DB_URL to a different value.

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.DB.URL != "postgres://user:pass@localhost:5432/mfapp-db" {
			t.Errorf("DB.URL = %q, want the MFAPP_DATABASE_URL value", cfg.DB.URL)
		}
	})

	t.Run("DB_URL used as fallback when MFAPP_DATABASE_URL unset", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("MFAPP_DATABASE_URL", "")

		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.DB.URL != requiredEnv["DB_URL"] {
			t.Errorf("DB.URL = %q, want %q (DB_URL fallback)", cfg.DB.URL, requiredEnv["DB_URL"])
		}
	})

	t.Run("neither MFAPP_DATABASE_URL nor DB_URL set produces error naming both", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("MFAPP_DATABASE_URL", "")
		t.Setenv("DB_URL", "")

		_, err := config.Load()
		if err == nil {
			t.Fatal("expected an error when neither MFAPP_DATABASE_URL nor DB_URL is set, got nil")
		}
		for _, field := range []string{"MFAPP_DATABASE_URL", "DB_URL"} {
			if !strings.Contains(err.Error(), field) {
				t.Errorf("error should mention %q, got: %v", field, err)
			}
		}
	})

	t.Run("invalid DEPLOY_MODE produces validation error", func(t *testing.T) {
		clearProviderEnv(t)
		setEnv(t, requiredEnv)
		t.Setenv("DEPLOY_MODE", "docker-compose")

		_, err := config.Load()
		if err == nil {
			t.Fatal("expected an error for invalid DEPLOY_MODE, got nil")
		}
		if !strings.Contains(err.Error(), "DEPLOY_MODE") {
			t.Errorf("error should mention DEPLOY_MODE, got: %v", err)
		}
		if !strings.Contains(err.Error(), "docker-compose") {
			t.Errorf("error should include the bad value %q, got: %v", "docker-compose", err)
		}
		// The message is an operator's only hint at what to set instead, so
		// it must name every accepted value.
		for _, mode := range []string{"local", "serverless", "k8s", "container-host"} {
			if !strings.Contains(err.Error(), mode) {
				t.Errorf("error should enumerate the accepted value %q, got: %v", mode, err)
			}
		}
	})
}

func TestLoad_TrustedProxiesWarning(t *testing.T) {
	const marker = "AUTH_TRUSTED_PROXIES is empty"
	cases := []struct {
		mode, proxies string
		wantWarn      bool
	}{
		{"serverless", "", true},
		{"k8s", "", true},
		{"local", "", false},
		{"container-host", "", false},
		{"serverless", "10.0.0.0/8", false},
		{"k8s", "10.0.0.1", false},
	}
	for _, tc := range cases {
		t.Run(tc.mode+"/"+tc.proxies, func(t *testing.T) {
			clearProviderEnv(t)
			setEnv(t, requiredEnv)
			t.Setenv("DEPLOY_MODE", tc.mode)
			t.Setenv("CORS_ORIGINS", "")
			t.Setenv("AUTH_TRUSTED_PROXIES", tc.proxies)

			var buf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			if _, err := config.Load(); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := strings.Contains(buf.String(), marker); got != tc.wantWarn {
				t.Fatalf("warning present = %v, want %v; log: %s", got, tc.wantWarn, buf.String())
			}
		})
	}
}
