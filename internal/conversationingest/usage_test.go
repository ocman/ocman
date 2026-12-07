package conversationingest

import (
	"encoding/json"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/statev2"
)

func accountedSnapshot() *db.HistorySnapshot {
	snapshot := historySnapshot("accounted")
	snapshot.Session.ParentID = "parent"
	snapshot.Session.ProjectID = "project"
	snapshot.Messages = []db.Message{
		{ID: "message", SessionID: "session", TimeCreated: 1, Data: json.RawMessage(`{"role":"assistant","agent":"build","providerID":"anthropic","modelID":"claude","cost":0.25,"finish":"stop","time":{"completed":2},"tokens":{"input":10,"output":4,"reasoning":1,"cache":{"read":2,"write":3}}}`)},
		{ID: "failed", SessionID: "session", TimeCreated: 2, Data: json.RawMessage(`{"role":"assistant","providerID":"openai","modelID":"gpt","cost":0.5,"finish":"error","error":{"name":"Boom"},"tokens":{"input":7,"output":3}}`)},
	}
	snapshot.Parts = []db.Part{{ID: "part", SessionID: "session", MessageID: "message", Data: json.RawMessage(`{"type":"text","text":"accounted"}`)}}
	return snapshot
}

func TestNormalizeMapsAnalyticsFields(t *testing.T) {
	batch, _, err := Normalize(statev2.Key{InstanceID: "i", SessionID: "session"}, accountedSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	if batch.Session.ParentID != "parent" || batch.Session.ProjectID != "project" {
		t.Fatalf("session identity: %+v", batch.Session)
	}
	first, failed := batch.Messages[0], batch.Messages[1]
	if first.Agent != "build" || first.Provider != "anthropic" || first.Model != "anthropic/claude" || first.Cost != 0.25 || first.Finish != "stop" ||
		first.TokensInput != 10 || first.TokensOutput != 4 || first.TokensReasoning != 1 || first.TokensCacheRead != 2 || first.TokensCacheWrite != 3 ||
		first.HasError || first.ErrorName != "" {
		t.Fatalf("successful message: %+v", first)
	}
	if !failed.HasError || failed.ErrorName != "Boom" || failed.Finish != "error" || failed.Cost != 0.5 || failed.TokensCacheRead != 0 {
		t.Fatalf("failed message: %+v", failed)
	}
	if got := expectedUsage(batch); got.Messages != 2 || got.Cost != 0.75 || got.TokensInput != 17 || got.TokensOutput != 7 {
		t.Fatalf("expected usage: %+v", got)
	}
}

func TestNullErrorIsNotAFailure(t *testing.T) {
	snapshot := historySnapshot("ok")
	snapshot.Messages[0].Data = json.RawMessage(`{"role":"assistant","error":null}`)
	batch, _, err := Normalize(statev2.Key{InstanceID: "i", SessionID: "session"}, snapshot)
	if err != nil || batch.Messages[0].HasError {
		t.Fatalf("null error counted as failure: %+v %v", batch.Messages, err)
	}
}
