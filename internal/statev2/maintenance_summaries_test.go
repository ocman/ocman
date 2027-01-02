package statev2

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestMaintenanceSummariesMatchFullSummaries(t *testing.T) {
	d := openTestDB(t)
	register(t, d, "second")
	add := func(instance, id, parent string, change func(*Batch)) {
		b := summaryBatch(instance, id, parent)
		if change != nil {
			change(&b)
		}
		commit(t, d, b)
	}
	add("first", "finished", "", nil)
	add("first", "child", "finished", func(b *Batch) { b.Session.Subagent = true })
	add("first", "unfinished", "", func(b *Batch) { b.Messages[1].Finish, b.Messages[1].CompletedAt = "", 0 })
	add("first", "failed", "", func(b *Batch) { b.Messages[1].HasError, b.Messages[1].ErrorName = true, "Broken" })
	add("first", "empty", "", func(b *Batch) { b.Messages, b.Parts = nil, nil })
	add("first", "deleted", "", func(b *Batch) { b.Session.SourceDeleted = true })
	add("second", "elsewhere", "", nil)

	full, err := d.SessionSummaries(t.Context(), "first", "", "")
	if err != nil {
		t.Fatal(err)
	}
	light, err := d.MaintenanceSummaries(t.Context(), "first")
	if err != nil || len(light) != 5 || len(full) != 5 {
		t.Fatalf("light %d, full %d: %v", len(light), len(full), err)
	}
	for _, want := range full {
		i := slices.IndexFunc(light, func(s SessionSummary) bool { return s.SessionID == want.SessionID })
		if i < 0 {
			t.Fatalf("%s is missing", want.SessionID)
		}
		got := light[i]
		if got.Directory != want.Directory || got.ParentID != want.ParentID || got.Subagent != want.Subagent || got.UpdatedAt != want.UpdatedAt ||
			string(got.Extensions) != string(want.Extensions) || got.LatestMessageCreated != want.LatestMessageCreated ||
			got.Totals.CompletedAt != want.Totals.CompletedAt || got.Totals.PromptAt != want.Totals.PromptAt ||
			got.Totals.Role != want.Totals.Role || got.Totals.Finish != want.Totals.Finish || (got.Totals.Error == "") != (want.Totals.Error == "") {
			t.Errorf("%s: light %+v, full %+v", want.SessionID, got, want)
		}
	}
}

func TestMaintenanceSummariesFailClosed(t *testing.T) {
	d := openTestDB(t)
	if _, err := d.MaintenanceSummaries(t.Context(), ""); err == nil {
		t.Fatal("accepted missing scope")
	}
	commit(t, d, summaryBatch("first", "s", ""))
	if _, err := d.db.Exec(`DELETE FROM session_sidebar`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.MaintenanceSummaries(t.Context(), "first"); err == nil || !strings.Contains(err.Error(), "no sidebar row") {
		t.Fatalf("missing sidebar row = %v", err)
	}
	_ = d.Close()
	if _, err := d.MaintenanceSummaries(t.Context(), "first"); err == nil {
		t.Fatal("accepted closed store")
	}
}

func TestMaintenanceSummariesInMatchesFullRead(t *testing.T) {
	d := openTestDB(t)
	register(t, d, "second")
	for _, s := range []struct{ instance, id, directory string }{
		{"first", "exact", "/w/one"}, {"first", "nested", "/w/one/sub"}, {"first", "uncleaned", "/w//one/"}, {"first", "prefix", "/w/one0"},
		{"first", "none", ""}, {"first", "deleted", "/w/one"}, {"first", "empty", "/w/one"}, {"second", "exact", "/w/one"},
	} {
		b := summaryBatch(s.instance, s.id, "")
		b.Session.Directory, b.Session.SourceDeleted = s.directory, s.id == "deleted"
		if s.id == "empty" {
			b.Messages, b.Parts = nil, nil
		}
		commit(t, d, b)
	}
	full, err := d.MaintenanceSummaries(t.Context(), "first")
	if err != nil {
		t.Fatal(err)
	}
	for _, directories := range [][]string{{"/w/one"}, {"/w/one", "/w/one/sub", "/w//one/"}, {""}, {"/nowhere"}, nil} {
		var asked []string
		got, err := d.MaintenanceSummariesIn(t.Context(), "first", func(directory string) bool {
			asked = append(asked, directory)
			return slices.Contains(directories, directory)
		})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Sort(asked); !slices.Equal(asked, []string{"", "/w//one/", "/w/one", "/w/one/sub", "/w/one0"}) {
			t.Errorf("asked about %q, want each stored directory once", asked)
		}
		want := slices.DeleteFunc(slices.Clone(full), func(s SessionSummary) bool { return !slices.Contains(directories, s.Directory) })
		order := func(a, b SessionSummary) int { return strings.Compare(a.SessionID, b.SessionID) }
		slices.SortFunc(got, order)
		slices.SortFunc(want, order)
		if len(got) != len(want) || len(want) != 0 && !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %+v, want %+v", directories, got, want)
		}
	}
}

func TestMaintenanceSummariesInFailClosed(t *testing.T) {
	d := openTestDB(t)
	nothing := func(string) bool { return false }
	if _, err := d.MaintenanceSummariesIn(t.Context(), "", nothing); err == nil {
		t.Error("accepted missing scope")
	}
	commit(t, d, summaryBatch("first", "s", ""))
	other := summaryBatch("first", "other", "")
	other.Session.Directory = "/other"
	commit(t, d, other)
	ctx, cancel := context.WithCancel(t.Context())
	asked := 0
	if _, err := d.MaintenanceSummariesIn(ctx, "first", func(string) bool { asked++; cancel(); return false }); !errors.Is(err, context.Canceled) || asked != 1 {
		t.Errorf("asked about %d directories after cancellation: %v", asked-1, err)
	}
	if _, err := d.db.Exec(`DELETE FROM session_sidebar`); err != nil {
		t.Fatal(err)
	}
	// Its directory is unknown to the scoped read, so it may be in the checkout.
	if _, err := d.MaintenanceSummariesIn(t.Context(), "first", nothing); err == nil || !strings.Contains(err.Error(), "no sidebar row") {
		t.Errorf("missing sidebar row = %v", err)
	}
	_ = d.Close()
	if _, err := d.MaintenanceSummariesIn(t.Context(), "first", nothing); err == nil {
		t.Error("accepted closed store")
	}
}

// A filter on role makes SQLite prefer analytics_fact_runtime, which walks every
// fact of the instance for each session.
func TestMaintenanceSummariesInPlan(t *testing.T) {
	d := openTestDB(t)
	plan := func(statement string, args ...any) string {
		rows, err := d.reader().Query("EXPLAIN QUERY PLAN "+statement, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out strings.Builder
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			out.WriteString(detail + "\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	got := plan(maintenanceSummariesIn, "first", `["/repo"]`)
	for _, want := range []string{"SEARCH f USING PRIMARY KEY (instance_id=? AND session_id=?)", "sidebar_directory (instance_id=? AND directory=?)", "SEARCH s USING INDEX sqlite_autoindex_session_1 (instance_id=? AND id=?)"} {
		if !strings.Contains(got, want) {
			t.Errorf("plan lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "analytics_fact_runtime") || strings.Contains(got, "analytics_fact_window") {
		t.Errorf("walks the facts of the instance by role:\n%s", got)
	}
	for _, statement := range []string{maintenanceDirectories, maintenanceUnprojected} {
		if got := plan(statement, "first"); !strings.Contains(got, "COVERING INDEX") {
			t.Errorf("reads whole rows:\n%s", got)
		}
	}
}

func TestSessionAncestryMatchesParents(t *testing.T) {
	d := openTestDB(t)
	for _, s := range [][2]string{{"root", ""}, {"child", "root"}, {"grandchild", "child"}, {"sibling", "root"}, {"loop-a", "loop-b"}, {"loop-b", "loop-a"}, {"orphan", "gone"}, {"gone", "root"}} {
		b := summaryBatch("first", s[0], s[1])
		b.Session.SourceDeleted = s[0] == "gone"
		commit(t, d, b)
	}
	linked := summaryBatch("first", "linked", "child")
	linked.Session.Extensions = []byte(`{"SourceChild":false}`)
	commit(t, d, linked)
	parents, err := d.SessionParents(t.Context(), "first")
	if err != nil {
		t.Fatal(err)
	}
	for seed, want := range map[string][]string{"root": {"root"}, "grandchild": {"child", "grandchild", "root"}, "loop-a": {"loop-a", "loop-b"}, "orphan": {"orphan"}, "gone": nil, "unknown": nil, "linked": {"linked"}} {
		got, err := d.SessionAncestry(t.Context(), "first", []string{seed})
		if err != nil {
			t.Fatal(err)
		}
		if ids := slices.Sorted(maps.Keys(got)); !slices.Equal(ids, want) {
			t.Errorf("%s: ancestry %q, want %q", seed, ids, want)
		}
		for id, parent := range got {
			if known, ok := parents[id]; !ok || known != parent {
				t.Errorf("%s: parent of %s is %q, want %q", seed, id, parent, known)
			}
		}
	}
	if got, err := d.SessionAncestry(t.Context(), "first", nil); err != nil || len(got) != 0 {
		t.Errorf("no seeds = %v, %v", got, err)
	}
	ids, err := d.SessionIDs(t.Context(), "first")
	if err != nil || len(ids) != len(parents)+1 {
		t.Errorf("%d session IDs, want %d and the deleted one: %v", len(ids), len(parents), err)
	}
	_, missingIDs := d.SessionIDs(t.Context(), "")
	_, missingSeeds := d.SessionAncestry(t.Context(), "", []string{"root"})
	_ = d.Close()
	_, closedIDs := d.SessionIDs(t.Context(), "first")
	_, closedSeeds := d.SessionAncestry(t.Context(), "first", []string{"root"})
	for i, err := range []error{missingIDs, missingSeeds, closedIDs, closedSeeds} {
		if err == nil {
			t.Errorf("read %d accepted a missing scope or a closed store", i)
		}
	}
}
