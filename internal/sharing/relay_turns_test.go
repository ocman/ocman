package sharing

import (
	"encoding/json"
	"errors"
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
	}, Parts: []db.Part{
		{ID: "old-text", MessageID: "old-reply", Data: json.RawMessage(`{}`)},
		{ID: "new-text", MessageID: "new-reply", Data: json.RawMessage(`{}`)},
		{ID: "open-text", MessageID: "open-reply", Data: json.RawMessage(`{}`)},
	}}
}

func TestShareTurnsAfterCursorSkipsPublishedAndUnfinishedTurns(t *testing.T) {
	detail := turnFixture()
	link := state.ShareLink{RelayFollowsTurns: true, RelayTurnCursor: "old-reply", RelayTurnCursorAt: 2}
	backlog := shareTurnsAfter(detail, link)
	if len(backlog.Turns) != 1 {
		t.Fatalf("turns = %+v", backlog.Turns)
	}
	turn := backlog.Turns[0]
	if turn.Cursor != "new-reply" || turn.CursorAt != 6 || len(turn.Messages) != 3 || turn.Messages[0].ID != "new-prompt" ||
		len(turn.Parts) != 1 || turn.Parts[0].ID != "new-text" {
		t.Fatalf("turn = %+v", turn)
	}
	link.RelayTurnCursor, link.RelayTurnCursorAt = turn.Cursor, turn.CursorAt
	if backlog := shareTurnsAfter(detail, link); len(backlog.Turns) != 0 {
		t.Fatal("a repeated idle notification republished a turn")
	}
}

func TestShareTurnsAfterRemovedCursorResumesAfterItsTimestamp(t *testing.T) {
	detail := turnFixture()
	link := state.ShareLink{RelayFollowsTurns: true, RelayTurnCursor: "removed-reply", RelayTurnCursorAt: 3}
	backlog := shareTurnsAfter(detail, link)
	if len(backlog.Turns) != 1 || backlog.Turns[0].Messages[0].ID != "new-prompt" {
		t.Fatalf("turns = %+v", backlog.Turns)
	}
	link.RelayTurnCursorAt = 9
	if backlog := shareTurnsAfter(detail, link); len(backlog.Turns) != 0 {
		t.Fatal("a removed cursor republished earlier turns")
	}
}

func TestPackShareTurnsTakesTheLongestRunThatFits(t *testing.T) {
	backlog := shareTurnsAfter(turnFixture(), state.ShareLink{RelayFollowsTurns: true})
	if len(backlog.Turns) != 2 {
		t.Fatalf("turns = %+v", backlog.Turns)
	}
	full := errors.New("full")
	for _, tc := range []struct {
		name   string
		fits   func(int) error
		cursor string
		err    error
	}{
		{"both turns in one chunk", func(n int) error { return nil }, "new-reply", nil},
		{"one chunk left", func(n int) error {
			if n > 1 {
				return full
			}
			return nil
		}, "new-reply", nil},
		{"no room", func(int) error { return full }, "", full},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chunks, cursor, _, err := packShareTurns(backlog, 1<<20, tc.fits)
			if !errors.Is(err, tc.err) || cursor != tc.cursor || (err == nil && len(chunks) != 1) {
				t.Fatalf("chunks = %d, cursor = %q, err = %v", len(chunks), cursor, err)
			}
		})
	}
}

func TestPackShareTurnsStopsAtTheFirstRunThatDoesNotFit(t *testing.T) {
	backlog := shareTurnsAfter(turnFixture(), state.ShareLink{RelayFollowsTurns: true})
	// A tiny budget gives every row its own chunk, so the first turn alone
	// needs fewer chunks than both turns together.
	first, _, _ := backlog.batch(1)
	one, err := splitShareSnapshot(first.Session, first.Messages, first.Parts, 1)
	if err != nil {
		t.Fatal(err)
	}
	chunks, cursor, _, err := packShareTurns(backlog, 1, func(n int) error {
		if n > len(one) {
			return errors.New("full")
		}
		return nil
	})
	if err != nil || cursor != "old-reply" || len(chunks) != len(one) {
		t.Fatalf("chunks = %d, cursor = %q, err = %v", len(chunks), cursor, err)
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
