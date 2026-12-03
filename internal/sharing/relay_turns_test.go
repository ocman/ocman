package sharing

import (
	"encoding/json"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

func turnFixture() *platforms.SessionDetail {
	return &platforms.SessionDetail{Session: &db.Session{ID: "shared"}, Messages: []db.Message{
		{ID: "old-prompt", TimeCreated: 1, Data: json.RawMessage(`{"role":"user"}`)},
		{ID: "old-reply", TimeCreated: 2, Data: json.RawMessage(`{"role":"assistant","finish":"stop"}`)},
		{ID: "new-prompt", TimeCreated: 4, Data: json.RawMessage(`{"role":"user"}`)},
		{ID: "new-step", TimeCreated: 5, Data: json.RawMessage(`{"role":"assistant","finish":"tool-calls"}`)},
		{ID: "new-reply", TimeCreated: 6, Data: json.RawMessage(`{"role":"assistant","finish":"stop"}`)},
		{ID: "open-prompt", TimeCreated: 7, Data: json.RawMessage(`{"role":"user"}`)},
		{ID: "open-reply", TimeCreated: 8, Data: json.RawMessage(`{"role":"assistant"}`)},
	}}
}

func TestShareTurnsAfterCursorSkipsPublishedAndUnfinishedTurns(t *testing.T) {
	detail := turnFixture()
	link := state.ShareLink{RelayFollowsTurns: true, RelayTurnCursor: "old-reply", RelayTurnCursorAt: 2}
	turn, cursor, at := shareTurnsAfter(detail, link)
	if cursor != "new-reply" || at != 6 || len(turn.Messages) != 3 || turn.Messages[0].ID != "new-prompt" {
		t.Fatalf("turn = %v, cursor = %q at %d", turn.Messages, cursor, at)
	}
	link.RelayTurnCursor, link.RelayTurnCursorAt = cursor, at
	if turn, cursor, _ := shareTurnsAfter(detail, link); turn.Session != nil || cursor != "" {
		t.Fatal("a repeated idle notification republished a turn")
	}
}

func TestShareTurnsAfterRemovedCursorResumesAfterItsTimestamp(t *testing.T) {
	detail := turnFixture()
	link := state.ShareLink{RelayFollowsTurns: true, RelayTurnCursor: "removed-reply", RelayTurnCursorAt: 3}
	turn, cursor, _ := shareTurnsAfter(detail, link)
	if cursor != "new-reply" || turn.Messages[0].ID != "new-prompt" {
		t.Fatalf("turn = %v, cursor = %q", turn.Messages, cursor)
	}
	link.RelayTurnCursorAt = 9
	if turn, _, _ := shareTurnsAfter(detail, link); turn.Session != nil {
		t.Fatal("a removed cursor republished earlier turns")
	}
}

func TestNewShareFollowsFromItsSnapshot(t *testing.T) {
	if id, at := lastCompletedReply(turnFixture().Messages); id != "new-reply" || at != 6 {
		t.Fatalf("cursor = %q at %d", id, at)
	}
	if id, _ := lastCompletedReply(nil); id != "" {
		t.Fatalf("empty transcript cursor = %q", id)
	}
}
