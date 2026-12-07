package statev2

import (
	"encoding/json"
	"testing"
)

// Composer defaults come from the newest root session; a subagent's agent
// is never offered, whatever its title says.
func TestConversationDefaultsSkipSubagents(t *testing.T) {
	d := openTestDB(t)
	session := func(id string, updated int64, subagent bool, agent string) Batch {
		b := fixture("first")
		b.Checkpoint, b.Complete = nil, true
		b.Session.SessionID, b.Session.Title, b.Session.UpdatedAt, b.Session.Subagent = id, "Find the config loader", updated, subagent
		b.Session.ReadFormat = ConversationReadFormat
		b.Messages = []Message{{ID: id + "-a", Role: "assistant", Agent: agent, CreatedAt: updated, CompletedAt: updated,
			ConversationVisible: true, Extensions: json.RawMessage(`{"role":"assistant","agent":"` + agent + `"}`)}}
		b.Parts = nil
		return b
	}
	commit(t, d, session("root", 100, false, "build"))
	commit(t, d, session("helper", 200, true, "explore"))
	commit(t, d, session("current", 300, false, ""))
	page, err := d.ReadConversation(t.Context(), Key{InstanceID: "first", SessionID: "current"}, 30, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Conversation.DefaultAgent != "build" {
		t.Fatalf("default agent = %q, want the root session's", page.Conversation.DefaultAgent)
	}
}
