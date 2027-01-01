package sessionhandoff

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/state/statetest"
)

func TestBindingsCommittedReadsOnlyRequestedConversations(t *testing.T) {
	store := statetest.Open(t, Schema)
	m := &Module{Deps: Deps{Store: store}}
	if got, err := m.BindingsCommitted(t.Context(), []string{"a"}); err != nil || len(got) != 0 {
		t.Fatalf("without switches: %+v %v", got, err)
	}
	for _, root := range []string{"a", "b", "c"} {
		if _, err := store.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES
			(?1,0,?1,'first',0,1),(?1,1,?1||'-retired','second',1,2),(?1,2,?1||'-live','third',2,NULL)`, root); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		ids  []string
		want []string
	}{
		{nil, nil},
		{[]string{"unrelated"}, nil},
		{[]string{"a"}, []string{"a"}},
		{[]string{"b-live"}, []string{"b"}},
		{[]string{"a", "a-live", "c-live"}, []string{"a", "c"}},
		{[]string{"b-retired"}, nil}, // a retired execution holds no state of its own
	} {
		got, err := m.BindingsCommitted(t.Context(), tc.ids)
		if err != nil {
			t.Fatal(err)
		}
		var roots []string
		for _, b := range got {
			if b != (SidebarBinding{Root: b.Root, Original: "first", Platform: "third", Binding: b.Root + "-live"}) {
				t.Errorf("%v: binding = %+v", tc.ids, b)
			}
			roots = append(roots, b.Root)
		}
		slices.Sort(roots)
		if !slices.Equal(roots, tc.want) {
			t.Errorf("%v: roots = %v, want %v", tc.ids, roots, tc.want)
		}
	}

	rows, err := store.ReadOnlySQL().Query("EXPLAIN QUERY PLAN "+stateBindingsQuery, `["a"]`)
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
		for _, table := range []string{"s", "a", "o", "session_segment"} {
			if strings.HasPrefix(detail, fmt.Sprintf("SCAN %s", table)) && !strings.HasPrefix(detail, "SCAN ids") {
				t.Errorf("full scan: %s", detail)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
