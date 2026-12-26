package owned

import (
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
)

// The session list hides subagents, so activity must not depend on it.
func TestSessionActivityIncludesSubagentsTheListHides(t *testing.T) {
	a, p, id := storedFixture(t)
	p.rows = append(p.rows, db.Session{ID: "native-child", ParentID: "native", Directory: "/stored"})
	child, err := a.canonical(t.Context(), "native-child")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.history.Commit(t.Context(), statev2.Batch{Session: statev2.Session{Key: statev2.Key{InstanceID: "source", SessionID: child.ID},
		ParentID: id, Directory: "/stored", UpdatedAt: 80, Subagent: true, ReadFormat: statev2.ConversationReadFormat}}); err != nil {
		t.Fatal(err)
	}
	rows, err := a.Sessions(t.Context(), "", 0)
	if err != nil || len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("listed %+v, %v; want only the parent", rows, err)
	}
	if at, err := platforms.ReadSessionActivity(t.Context(), a, id); err != nil || at != 80 {
		t.Fatalf("activity %d, %v; want the subagent's 80", at, err)
	}
	if _, err := a.SessionActivity(t.Context(), "missing"); err == nil {
		t.Fatal("unknown session has activity")
	}
}
