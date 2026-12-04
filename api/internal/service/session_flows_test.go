package service

import (
	"errors"
	"fmt"
	"testing"

	"github.com/moduleforge/core-api/apiresp"
	"github.com/moduleforge/mod-users/api/internal/useraction"
)

// gateRefusal returns the step-up action the app gate demands as a refusal and
// every other error as an internal error.
func TestGateRefusal_ClassifiesStepUpAsRefusal(t *testing.T) {
	t.Parallel()

	stepUp := apiresp.ActionRequired(useraction.StepUpRequired, "Confirm your identity to continue.", "/step-up", nil)
	wrapped := fmt.Errorf("sessions: app gate: %w", stepUp)

	refusal, internal := gateRefusal(wrapped)
	if internal != nil || !errors.Is(refusal, stepUp) {
		t.Fatalf("gateRefusal(step-up) = refusal %v, internal %v; want the step-up as a refusal", refusal, internal)
	}

	other := errors.New("sessions: app gate: database unavailable")
	refusal, internal = gateRefusal(other)
	if refusal != nil || !errors.Is(internal, other) {
		t.Fatalf("gateRefusal(other) = refusal %v, internal %v; want an internal error", refusal, internal)
	}
}
