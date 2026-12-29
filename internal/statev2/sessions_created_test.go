package statev2

import (
	"maps"
	"testing"
)

func TestSessionsCreated(t *testing.T) {
	d := openTestDB(t)
	register(t, d, "second")
	for _, s := range []struct {
		instance, id string
		created      int64
	}{{"first", "a", 20}, {"second", "a", 10}, {"first", "b", 30}, {"first", "undated", 0}, {"first", "unasked", 5}} {
		b := summaryBatch(s.instance, s.id, "")
		b.Session.CreatedAt = s.created
		commit(t, d, b)
	}
	got, err := d.SessionsCreated(t.Context(), []string{"a", "b", "b", "undated", "gone"})
	if err != nil || !maps.Equal(got, map[string]int64{"a": 10, "b": 30}) {
		t.Fatalf("created=%v err=%v", got, err)
	}
	if got, err := d.SessionsCreated(t.Context(), nil); err != nil || len(got) != 0 {
		t.Fatalf("no IDs: %v err=%v", got, err)
	}
	_ = d.Close()
	if _, err := d.SessionsCreated(t.Context(), []string{"a"}); err == nil {
		t.Fatal("closed store must be reported")
	}
}
