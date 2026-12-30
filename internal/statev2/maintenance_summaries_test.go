package statev2

import (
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
