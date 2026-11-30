package auth

import (
	"context"
	"crypto/ed25519"
	"errors"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/moduleforge/mod-users/api/internal/config"
)

// verifyOnlyConfig is what a client app of a remote authorization host loads
// without a JWT_SIGNING_KEY: only the host's public keys.
func verifyOnlyConfig(keys map[string]ed25519.PublicKey) config.LocalAuthConfig {
	return config.LocalAuthConfig{
		VerifyOnly:          true,
		JWTVerifyPublicKeys: keys,
		LocalIssuer:         eddsaTestIssuer,
	}
}

func TestVerifyOnlySignerIsNil(t *testing.T) {
	t.Parallel()
	s, err := NewSigner(verifyOnlyConfig(nil))
	if err != nil || s != nil {
		t.Fatalf("NewSigner(verify-only) = (%v, %v), want (nil, nil)", s, err)
	}
	// A nil Signer never signs.
	if _, err := s.Sign(testClaims(time.Now().Add(time.Hour))); err == nil {
		t.Error("a nil Signer signed a token")
	}
}

// Verify-only needs both the flag and the absence of a signing key: without
// the flag a missing key stays an error, and a key that is present is used.
func TestSignerRequiresAKeyUnlessVerifyOnly(t *testing.T) {
	t.Parallel()
	if _, err := NewSigner(config.LocalAuthConfig{}); err == nil {
		t.Error("NewSigner without a key and without VerifyOnly should fail")
	}
	_, priv := eddsaKey(t)
	s, err := NewSigner(config.LocalAuthConfig{VerifyOnly: true, JWTSigningKey: priv})
	if err != nil || s == nil {
		t.Fatalf("NewSigner(verify-only flag with a key) = (%v, %v), want a signer", s, err)
	}
}

func TestVerifyOnlyVerifierUsesTheHostKeysOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	hostPub, hostPriv := eddsaKey(t)
	_, strangerPriv := eddsaKey(t)
	exp := time.Now().Add(time.Hour)

	v, err := NewLocalVerifier(ctx, verifyOnlyConfig(map[string]ed25519.PublicKey{"host": hostPub}))
	if err != nil {
		t.Fatalf("NewLocalVerifier: %v", err)
	}
	if _, err := v.Verify(ctx, signEdDSA(t, hostPriv, "host", testClaims(exp))); err != nil {
		t.Errorf("a token the host signed: %v", err)
	}
	mustReject(t, v, signEdDSA(t, strangerPriv, "host", testClaims(exp)), "token signed by a key the app was not given")
	mustReject(t, v, signEdDSA(t, strangerPriv, "", testClaims(exp)), "token without a kid signed by a stranger")
}

func TestVerifyOnlyVerifierNeedsAKey(t *testing.T) {
	t.Parallel()
	if _, err := NewLocalVerifier(context.Background(), verifyOnlyConfig(nil)); err == nil {
		t.Error("a verify-only verifier without any key should fail")
	}
	// Without the flag, no signing key stays an error even with verify keys.
	pub, _ := eddsaKey(t)
	lc := config.LocalAuthConfig{JWTVerifyPublicKeys: map[string]ed25519.PublicKey{"k": pub}, LocalIssuer: eddsaTestIssuer}
	if _, err := NewLocalVerifier(context.Background(), lc); err == nil {
		t.Error("NewLocalVerifier without a signing key and without VerifyOnly should fail")
	}
}

func TestVerifyOnlyOAuthHasNoStateSigner(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o, err := NewOAuth(ctx, &config.Config{LocalAuth: verifyOnlyConfig(nil)})
	if err != nil {
		t.Fatalf("NewOAuth(verify-only): %v", err)
	}
	if o.StateSigner != nil {
		t.Fatal("verify-only OAuth holds a state signer")
	}

	// A provider that initialized cannot start or finish a flow without one.
	o.States = map[string]*ProviderState{
		"google": {ID: "google", InitOK: true, OAuthCfg: &oauth2.Config{}},
	}
	if _, _, err := o.authorize("google", "/", StatePayload{Flow: FlowLogin, TestMode: true}); err == nil {
		t.Error("authorize succeeded without a state signer")
	}
	_, _, err = o.Exchange(ctx, "google", "code", "state", "state")
	if !errors.Is(err, ErrStateValidation) {
		t.Errorf("Exchange without a state signer = %v, want ErrStateValidation", err)
	}

	// Without the flag, no key at all remains a construction failure.
	if _, err := NewOAuth(ctx, &config.Config{}); err == nil {
		t.Error("NewOAuth without a key and without VerifyOnly should fail")
	}
}
