package protocol

import (
	"errors"
	"strings"
	"testing"
)

func TestSessionActivityValidation(t *testing.T) {
	valid := SessionActivity{SessionID: "ses", TurnID: "turn:1", ActivityID: "tool:1", Tool: "bash", Title: "Run the tests", State: SessionActivityRunning}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*SessionActivity){
		"session":    func(a *SessionActivity) { a.SessionID = "" },
		"turn":       func(a *SessionActivity) { a.TurnID = "" },
		"activity":   func(a *SessionActivity) { a.ActivityID = "" },
		"tool":       func(a *SessionActivity) { a.Tool = strings.Repeat("a", 129) },
		"state":      func(a *SessionActivity) { a.State = "pending" },
		"two lines":  func(a *SessionActivity) { a.Title = "a\nb" },
		"long title": func(a *SessionActivity) { a.Title = strings.Repeat("a", SessionMaxActivityTitleBytes+1) },
		"start":      func(a *SessionActivity) { a.StartedAt = -1 },
		"end":        func(a *SessionActivity) { a.EndedAt = -1 },
	} {
		a := valid
		change(&a)
		if a.Validate() == nil {
			t.Errorf("%s: accepted %+v", name, a)
		}
	}
	for _, text := range []string{" a\n\tb\x00 ", strings.Repeat("é", 150), "bad \xff text", strings.Repeat("a", 199) + " b"} {
		a := valid
		if a.Title = SessionActivityTitle(text); a.Title == "" || a.Validate() != nil {
			t.Errorf("%q became %q", text, a.Title)
		}
	}
}

func TestSessionActivityAllowedNeedsMinor13(t *testing.T) {
	d := sessionDescription()
	for version, ok := range map[Version]bool{ReasoningSessionCapability.Version: false, ActivitySessionCapability.Version: true} {
		d.Capabilities = []Capability{{Name: "session", Version: version}}
		if err := SessionActivityAllowed(d, []string{SessionRunGrant}); ok != (err == nil) {
			t.Errorf("version %+v: %v", version, err)
		}
	}
	if SessionActivityAllowed(d, nil) == nil {
		t.Error("allowed without a grant")
	}
	h := &sessionHarness{description: d, grants: []string{SessionRunGrant}, project: "/repo"}
	var wire *WireError
	if err := h.broker().Activity(t.Context(), "org.example.run", "op", SessionActivity{}); !errors.As(err, &wire) || wire.Category != ErrorInvalidArgument {
		t.Errorf("invalid activity: %v", err)
	}
}
