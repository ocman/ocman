package sessionhandoff

import (
	"maps"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/state/statetest"
)

// A batch names the platform ActiveCommitted names for each ID, whether the ID
// is the conversation, its active execution or a retired one.
func TestActivePlatformsMatchesActiveCommitted(t *testing.T) {
	store := statetest.Open(t, Schema)
	m := &Module{Deps: Deps{Store: store}}
	for _, root := range []string{"a", "b"} {
		if _, err := store.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES
			(?1,0,?1,'first',0,1),(?1,1,?1||'-retired','second',1,2),(?1,2,?1||'-live','third-'||?1,2,NULL)`, root); err != nil {
			t.Fatal(err)
		}
	}
	// A conversation without an active segment, and an execution in two.
	if _, err := store.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES
		('ended',0,'ended','first',0,1),('c',0,'a-retired','fourth',0,NULL)`); err != nil {
		t.Fatal(err)
	}
	ids := []string{"", "unrelated", "a", "a-live", "a-retired", "b-live", "b", "b", "ended"}
	got, err := m.ActivePlatforms(t.Context(), ids)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, id := range ids {
		a, err := m.ActiveCommitted(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if a.Root != "" {
			want[id] = a.Platform
		}
	}
	if len(want) != 5 || !maps.Equal(got, want) {
		t.Fatalf("batch = %v, single = %v", got, want)
	}
	for _, m := range []*Module{{}, m} {
		if got, err := m.ActivePlatforms(t.Context(), nil); err != nil || len(got) != 0 {
			t.Fatalf("nothing requested: %v %v", got, err)
		}
	}

	rows, err := store.ReadOnlySQL().Query("EXPLAIN QUERY PLAN "+activePlatformsQuery, `["a"]`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(detail, "SCAN") && !strings.Contains(detail, "VIRTUAL TABLE") {
			t.Errorf("full scan: %s", detail)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SQL().Exec(`ALTER TABLE session_segment RENAME TO gone`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ActivePlatforms(t.Context(), ids); err == nil {
		t.Fatal("unreadable history reported no switches")
	}
}
