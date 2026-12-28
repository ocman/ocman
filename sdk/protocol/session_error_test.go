package protocol

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSessionCompletedErrorValidation(t *testing.T) {
	for _, tt := range []struct {
		name string
		c    SessionCompleted
		ok   bool
	}{
		{"error without text", SessionCompleted{SessionID: "ses_1", Error: "out of credits"}, true},
		{"error with partial text", SessionCompleted{SessionID: "ses_1", Text: "partial", Error: "out of credits"}, true},
		{"neither", SessionCompleted{SessionID: "ses_1"}, false},
		{"invalid text", SessionCompleted{SessionID: "ses_1", Text: "a\x00b", Error: "failed"}, false},
		{"multiline error", SessionCompleted{SessionID: "ses_1", Error: "a\nb"}, false},
		{"oversized error", SessionCompleted{SessionID: "ses_1", Error: strings.Repeat("x", SessionMaxErrorBytes+1)}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.c.Validate(); (err == nil) != tt.ok {
				t.Fatalf("Validate() = %v, want ok %v", err, tt.ok)
			}
		})
	}
}

func TestSessionErrorText(t *testing.T) {
	if got := SessionErrorText("  out of\n\tcredits\x00 "); got != "out of credits" {
		t.Fatalf("normalized error = %q", got)
	}
	got := SessionErrorText(strings.Repeat("é", SessionMaxErrorBytes))
	if len(got) > SessionMaxErrorBytes || (SessionCompleted{SessionID: "ses_1", Error: got}).Validate() != nil {
		t.Fatalf("clipped error is invalid: %d bytes", len(got))
	}
}

func TestSessionCompletedErrorNegotiation(t *testing.T) {
	for _, tt := range []struct {
		name       string
		capability Capability
		text       string
		wantError  string
		wantTurn   string
		category   ErrorCategory
	}{
		{"current", ErrorSessionCapability, "", "out of credits", "turn:1", ""},
		{"older keeps text", ManagedSessionCapability, "partial", "", "turn:1", ""},
		{"before turn IDs", FollowupSessionCapability, "partial", "", "", ""},
		{"older without text", ManagedSessionCapability, "", "", "", ErrorNotFound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var sent *SessionCompleted
			b := NewSessionBroker(func(_ context.Context, _ string, use func(Description, []string, Config) error) error {
				return use(Description{Capabilities: []Capability{tt.capability}}, []string{SessionRunGrant}, Config{})
			}, nil, func(_ context.Context, _ string, call Call) (<-chan Reply, error) {
				sent = new(SessionCompleted)
				if err := json.Unmarshal(call.Params, sent); err != nil {
					return nil, err
				}
				replies := make(chan Reply, 1)
				replies <- Reply{Message: Envelope{Type: TypeResult, Result: &Result{Value: json.RawMessage(`{}`)}}}
				return replies, nil
			})
			err := b.Completed(t.Context(), "p", "sess-out:1", SessionCompleted{SessionID: "ses_1", TurnID: "turn:1", Text: tt.text, Error: "out of credits"})
			if tt.category != "" {
				if RequestError(err).Category != tt.category || sent != nil {
					t.Fatalf("err = %v, sent = %+v", err, sent)
				}
				return
			}
			if err != nil || sent.Error != tt.wantError || sent.Text != tt.text || sent.TurnID != tt.wantTurn {
				t.Fatalf("err = %v, sent = %+v", err, sent)
			}
		})
	}
}
