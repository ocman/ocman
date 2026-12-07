package statev2

import (
	"encoding/json"
	"testing"
)

func summaryBatch(instance, id, parent string) Batch {
	return Batch{Session: Session{Key: Key{InstanceID: instance, SessionID: id}, Directory: "/repo", Title: id, ParentID: parent, CreatedAt: 1, UpdatedAt: 30, ReadFormat: ConversationReadFormat}, Messages: []Message{
		{ID: "u", Role: "user", ConversationVisible: true, CreatedAt: 10, Extensions: json.RawMessage(`{"role":"user"}`)},
		{ID: "a", Role: "assistant", ConversationVisible: true, Finish: "stop", CompletedAt: 25, Cost: 0.5, TokensInput: 7, TokensOutput: 3, TokensCacheRead: 2, TokensCacheWrite: 1, CreatedAt: 20, Position: 1, Extensions: json.RawMessage(`{"role":"assistant","providerID":"p","modelID":"model","finish":"stop","cost":0.5,"tokens":{"input":7,"output":3,"cache":{"read":2,"write":1}},"time":{"created":20,"completed":25}}`)},
	}, Parts: []Part{{ID: "p", MessageID: "u", Kind: "text", Text: "prose"}}}
}

func TestSummaryQueriesRejectMissingScopeAndClosedStores(t *testing.T) {
	d := openTestDB(t)
	queries := map[string]func() error{
		"summaries":   func() error { _, err := d.SessionSummaries(t.Context(), "", "", ""); return err },
		"parents":     func() error { _, err := d.SessionParents(t.Context(), ""); return err },
		"descendants": func() error { _, err := d.Descendants(t.Context(), Key{}); return err },
		"usage":       func() error { _, err := d.DescendantUsage(t.Context(), Key{}); return err },
	}
	for name, query := range queries {
		if query() == nil {
			t.Fatalf("%s accepted missing scope", name)
		}
	}
	_ = d.Close()
	queries = map[string]func() error{
		"summaries":   func() error { _, err := d.SessionSummaries(t.Context(), "first", "", ""); return err },
		"parents":     func() error { _, err := d.SessionParents(t.Context(), "first"); return err },
		"descendants": func() error { _, err := d.Descendants(t.Context(), Key{"first", "s"}); return err },
		"usage":       func() error { _, err := d.DescendantUsage(t.Context(), Key{"first", "s"}); return err },
	}
	for name, query := range queries {
		if query() == nil {
			t.Fatalf("%s accepted closed store", name)
		}
	}
}
