package statev2

import (
	"testing"

	"github.com/ocman/ocman/internal/sessionplan"
)

func TestSessionPlanReplacesByIDAndIgnoresStaleReplay(t *testing.T) {
	d := openTestDB(t)
	register(t, d, "second")
	ctx := t.Context()
	a := sessionplan.Plan{ID: "items", Kind: "items", Entries: []sessionplan.Entry{{Content: "First", Status: "pending"}}}
	b := sessionplan.Plan{ID: "markdown", Kind: "markdown", Markdown: "## Plan"}
	write := func(at int64, p sessionplan.Plan, removed, want bool) {
		t.Helper()
		changed, err := d.RecordSessionPlan(ctx, "first", "thread", sessionplan.Change{Plan: p, Removed: removed, ObservedAt: at})
		if err != nil || changed != want {
			t.Fatalf("record at %d: changed=%v, error=%v", at, changed, err)
		}
	}
	write(1, a, false, true)
	write(2, b, false, true)
	write(3, sessionplan.Plan{ID: a.ID, Kind: "markdown", Markdown: "Replaced"}, false, true)
	got, err := d.SessionPlans(ctx, "first", "thread")
	if err != nil || len(got) != 2 || got[0].Markdown != "Replaced" || len(got[0].Entries) != 0 || got[1].ID != b.ID {
		t.Fatalf("replaced plans = %+v, %v", got, err)
	}
	write(4, sessionplan.Plan{ID: "unknown"}, true, false)
	write(5, a, true, true)
	write(3, a, false, false)
	got, err = d.SessionPlans(ctx, "first", "thread")
	if err != nil || len(got) != 1 || got[0].ID != b.ID {
		t.Fatalf("remaining plans = %+v, %v", got, err)
	}
	if got, err := d.SessionPlans(ctx, "second", "thread"); err != nil || len(got) != 0 {
		t.Fatalf("plan leaked between sources: %+v, %v", got, err)
	}
}
