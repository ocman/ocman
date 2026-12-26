package statev2

import (
	"encoding/json"
	"testing"
)

func TestSessionActivityCoversDirectNativeChildren(t *testing.T) {
	d := openTestDB(t)
	if _, err := d.SessionActivity(t.Context(), Key{InstanceID: "i"}); err == nil {
		t.Fatal("incomplete key accepted")
	}
	if err := d.RegisterInstance(t.Context(), Instance{ID: "i", OwnerID: "owner", Platform: "opencode", SourceKey: "i"}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []Session{
		{Key: Key{SessionID: "parent"}, UpdatedAt: 10},
		{Key: Key{SessionID: "child"}, ParentID: "parent", UpdatedAt: 30, Subagent: true},
		{Key: Key{SessionID: "grandchild"}, ParentID: "child", UpdatedAt: 50, Subagent: true},
		{Key: Key{SessionID: "fork"}, ParentID: "parent", UpdatedAt: 70, Extensions: json.RawMessage(`{"SourceChild":false}`)},
		{Key: Key{SessionID: "other"}, UpdatedAt: 90},
	} {
		s.InstanceID = "i"
		if _, err := d.Commit(t.Context(), Batch{Session: s}); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]int64{"parent": 30, "grandchild": 50, "missing": 0} {
		if got, err := d.SessionActivity(t.Context(), Key{InstanceID: "i", SessionID: id}); err != nil || got != want {
			t.Errorf("%s: %d, %v; want %d", id, got, err, want)
		}
	}
}
