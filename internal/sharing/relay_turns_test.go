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

func TestPackShareTurnsSharesOnlySingleChunksOnRelaysWithLimits(t *testing.T) {
	backlog := shareTurnsAfter(turnFixture(), state.ShareLink{RelayFollowsTurns: true})
	if len(backlog.Turns) != 2 {
		t.Fatalf("turns = %+v", backlog.Turns)
	}
	first, _, _ := backlog.batch(1)
	tiny, err := splitShareSnapshot(first, 1)
	if err != nil {
		t.Fatal(err)
	}
	full := errors.New("full")
	for _, tc := range []struct {
		name   string
		budget int
		live   bool
		fits   func(int) error
		chunks int
		cursor string
		err    error
	}{
		{"turns share one chunk", 1 << 20, true, func(int) error { return nil }, 1, "new-reply", nil},
		{"older relay takes one turn", 1 << 20, false, func(int) error { return nil }, 1, "old-reply", nil},
		{"multi-chunk turn is not packed", 1, true, func(int) error { return nil }, len(tiny), "old-reply", nil},
		{"no room", 1 << 20, true, func(int) error { return full }, 0, "", full},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chunks, cursor, _, err := packShareTurns(backlog, tc.budget, tc.live, tc.fits)
			if !errors.Is(err, tc.err) || cursor != tc.cursor || len(chunks) != tc.chunks {
				t.Fatalf("chunks = %d, cursor = %q, err = %v", len(chunks), cursor, err)
			}
		})
	}
}
