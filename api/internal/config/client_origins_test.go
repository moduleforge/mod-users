package config_test

import (
	"context"
	"testing"
)

// The dynamic CORS policy's client-origin lookup is served on an
// authorization host and off on a client app (remote host mode), whatever
// the composition root installed.
func TestClientOriginLookup(t *testing.T) {
	lookup := func(context.Context, string) (bool, error) { return true, nil }

	host, err := loadWith(t, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if host.ClientOriginLookup() != nil {
		t.Error("a lookup is reported before one is installed")
	}
	host.SetClientOriginLookup(lookup)
	if host.ClientOriginLookup() == nil {
		t.Error("an authorization host does not report its installed lookup")
	}

	client, err := loadWith(t, remoteEnv(t))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	client.SetClientOriginLookup(lookup)
	if client.ClientOriginLookup() != nil {
		t.Error("a client app reports a client-origin lookup; its dynamic CORS policy must be off")
	}
}
