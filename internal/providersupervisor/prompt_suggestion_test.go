package providersupervisor

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestSnapshotRestatesSuggestionUntilNextTurn(t *testing.T) {
	s, err := New(t.TempDir(), Backend{Snapshot: func(context.Context, string) ([]providerprotocol.Event, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	suggested := func() string {
		t.Helper()
		var snap providerprotocol.Snapshot
		if err := json.Unmarshal(request(s, "GET", "/sessions/s/snapshot", "").Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		text := ""
		for _, e := range snap.Events {
			if e.Type == providerprotocol.EventPromptSuggestion {
				var p providerprotocol.PromptSuggestion
				_ = json.Unmarshal(e.Properties, &p)
				text = p.Text
			}
		}
		return text
	}
	suggest := func(text string) {
		t.Helper()
		if err := s.Publish(providerprotocol.PromptSuggestion{SessionID: "s", Text: text}.Event(), nil); err != nil {
			t.Fatal(err)
		}
	}
	suggest("run the tests")
	publish(t, s, "session.idle", `{"sessionID":"s"}`)
	if got := suggested(); got != "run the tests" {
		t.Fatalf("suggestion after idle = %q", got)
	}
	suggest("")
	if got := suggested(); got != "" {
		t.Fatalf("withdrawn suggestion = %q", got)
	}
	suggest("commit it")
	if err := s.BeginTurn("s", nil); err != nil {
		t.Fatal(err)
	}
	if got := suggested(); got != "" {
		t.Fatalf("suggestion survived the next turn: %q", got)
	}
}
