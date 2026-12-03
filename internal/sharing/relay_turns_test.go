package sharing

import (
	"encoding/json"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

func TestRemoteShareUpgradeCutoffDoesNotPublishOlderMisses(t *testing.T) {
	detail := &platforms.SessionDetail{Session: &db.Session{ID: "shared"}, Messages: []db.Message{
		{ID: "old-prompt", TimeCreated: 1, Data: json.RawMessage(`{"role":"user"}`)},
		{ID: "old-reply", TimeCreated: 2, Data: json.RawMessage(`{"role":"assistant","finish":"stop","time":{"completed":3}}`)},
		{ID: "new-prompt", TimeCreated: 4, Data: json.RawMessage(`{"role":"user"}`)},
		{ID: "new-reply", TimeCreated: 5, Data: json.RawMessage(`{"role":"assistant","finish":"stop","time":{"completed":7}}`)},
	}}
	ownerBaseline := "old-reply"
	detail.SharingBaseline = &ownerBaseline
	link := state.ShareLink{RelayTurnCutoff: 60000}
	turn, cursor, err := remoteShareTurns(detail, link)
	if err != nil || cursor != "new-reply" || len(turn.Messages) != 2 || turn.Messages[0].ID != "new-prompt" {
		t.Fatalf("appended messages = %v, cursor = %q, err = %v", turn.Messages, cursor, err)
	}
	link.RelayTurnCursor = cursor
	turn, cursor, err = remoteShareTurns(detail, link)
	if err != nil || cursor != "" || len(turn.Messages) != 0 {
		t.Fatal("an idle notification replayed an already published turn")
	}
}
