package owned

import (
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/statev2"
)

// The Lineage pane never marks a finished native subagent unread, so every
// conversation read must say which relatives are native subagents.
func TestStoredConversationMarksNativeSubagents(t *testing.T) {
	a, _ := historyFixture(t)
	rootID := ingest(t, a, &db.HistorySnapshot{Session: db.Session{ID: "root", Directory: "/repo"}, InferredStatus: db.StatusDone})
	childID := ingest(t, a, &db.HistorySnapshot{Session: db.Session{ID: "child", ParentID: "root", Directory: "/repo"}, InferredStatus: db.StatusDone, Subagent: true})
	check := func(name string) {
		t.Helper()
		for _, open := range []string{rootID, childID} {
			detail, err := a.Session(t.Context(), open, 0, 0)
			if err != nil {
				t.Fatal(name, err)
			}
			if detail.Session.SourceChild != (open == childID) || len(detail.SessionTree) != 2 {
				t.Fatalf("%s: session %+v, %d tree rows", name, detail.Session, len(detail.SessionTree))
			}
			for _, row := range detail.SessionTree {
				if row.SourceChild != (row.ID == childID) {
					t.Errorf("%s: opened %s: tree row %s sourceChild = %v", name, open, row.ID, row.SourceChild)
				}
			}
		}
	}
	check("current format")

	// Metadata from before the hierarchy format takes the catalog's native parent.
	key, err := a.storedKey(t.Context(), childID)
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.history.SessionState(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	s.ReadFormat, s.Extensions = statev2.SourceHierarchyReadFormat-1, []byte(`{"SourceChild":true}`)
	identity, err := a.storedIdentity(t.Context(), childID)
	if err != nil {
		t.Fatal(err)
	}
	if !storedSourceChild(s, identity) {
		t.Error("older format lost its native parent")
	}
	identity.NativeParentID = ""
	if storedSourceChild(s, identity) {
		t.Error("older format reported an application link as native")
	}
}
