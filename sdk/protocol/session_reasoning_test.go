package protocol

import (
	"errors"
	"testing"
)

func TestSessionRunReasoningNeedsModel(t *testing.T) {
	if err := (SessionRunParams{Prompt: "go", Reasoning: "high"}).Validate(); err == nil {
		t.Fatal("reasoning without a model accepted")
	}
	if err := (SessionRunParams{Prompt: "go", Model: "p/m", Reasoning: "high"}).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (SessionRunParams{Prompt: "go", Model: "p/m", Reasoning: "high\n"}).Validate(); err == nil {
		t.Fatal("control character in reasoning accepted")
	}
}

func TestSessionBrokerReasoningRequiresMinor12(t *testing.T) {
	for _, tc := range []struct {
		version Version
		ok      bool
	}{
		{ManagedSessionCapability.Version, false},
		{ErrorSessionCapability.Version, false},
		{ReasoningSessionCapability.Version, true},
	} {
		h := &sessionHarness{description: sessionDescription(), grants: []string{SessionRunGrant}, project: "/repo"}
		call := sessionRunEvent(t, SessionRunParams{Prompt: "verify", Model: "p/m", Reasoning: "high"})
		call.Version = tc.version
		_, err := h.broker().Run(t.Context(), "org.example.run", call)
		if tc.ok != (err == nil) || tc.ok != (len(h.started) == 1) {
			t.Fatalf("version %+v: err=%v started=%v", tc.version, err, h.started)
		}
		var wire *WireError
		if !tc.ok && !errors.As(err, &wire) {
			t.Fatalf("version %+v: unexpected error %v", tc.version, err)
		}
	}
}
