package statev2

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/sessioncompaction"
	"github.com/ocman/ocman/internal/sessionplan"
	"github.com/ocman/ocman/internal/sessionusage"
)

const (
	keyedA = "ocm_00000000-0000-4000-8000-00000000000a"
	keyedB = "ocm_00000000-0000-4000-8000-00000000000b"
	keyedC = "ocm_00000000-0000-4000-8000-00000000000d"
)

// Pre-v35 observations were keyed by native ID. The upgrade keeps them until
// the owner maps them to Ocman IDs. A row the owner cannot map yet is history,
// so it stays under its native key for a later startup instead of being lost.
func TestSessionObservationsMoveToOcmanIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	register(t, d, "first")
	// Recreate a v34 store: legacy tables holding native keys.
	if _, err := d.db.Exec(reportedUsageSchema + sessionPlanSchema + sessionCompactionSchema + sidebarBackgroundCompletionSchema + `
INSERT INTO sidebar_background_completion VALUES('owner','opencode','first','native-c',99),('owner','opencode','other-source','native-x',1);
INSERT INTO reported_usage VALUES('first','native-a',5,100,NULL,NULL,10),('first','native-b',6,100,NULL,NULL,10),('first','orphan',7,100,NULL,NULL,10);
INSERT INTO session_plan VALUES('first','native-a','plan','{"id":"plan","kind":"markdown","markdown":"old"}',1,1);
INSERT INTO session_compaction VALUES('first','native-a','c1',1,1,'{"id":"c1","status":"completed"}');
` + dropSessionMessages + `PRAGMA user_version=34`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if d, err = Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	for _, legacy := range []string{"reported_usage", "session_plan", "session_compaction"} {
		var n int
		if err := d.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name=?`, legacy).Scan(&n); err != nil || n != 0 {
			t.Fatalf("legacy table %s survived: %d %v", legacy, n, err)
		}
	}
	ctx := t.Context()
	natives, err := d.UnkeyedSessionObservations(ctx, "first")
	// Completions are scoped by owner, platform and source, not instance: the
	// other source's row is not this instance's.
	if err != nil || strings.Join(natives, ",") != "native-a,native-b,native-c,orphan" {
		t.Fatalf("unkeyed: %v %v", natives, err)
	}
	// A newer observation already written under the Ocman ID wins.
	if err := d.RecordReportedUsage(ctx, "first", keyedB, sessionusage.ReportedUsage{Used: 60, Size: 100, ObservedAt: 20}); err != nil {
		t.Fatal(err)
	}
	if err := d.RekeySessionObservations(ctx, "first", map[string]string{"native-a": keyedA, "native-b": keyedB, "native-c": keyedC}); err != nil {
		t.Fatal(err)
	}
	if natives, err := d.UnkeyedSessionObservations(ctx, "first"); err != nil || len(natives) != 1 || natives[0] != "orphan" {
		t.Fatalf("unkeyed after rekey: %v %v", natives, err)
	}
	var completedAt int64
	if err := d.db.QueryRow(`SELECT completed_at FROM sidebar_session_completion WHERE owner_id='owner' AND platform='opencode' AND source_key='first' AND session_id=?`, keyedC).Scan(&completedAt); err != nil || completedAt != 99 {
		t.Fatalf("background completion not moved: %d %v", completedAt, err)
	}
	if err := d.db.QueryRow(`SELECT completed_at FROM sidebar_session_completion WHERE source_key='other-source' AND session_id='native-x'`).Scan(&completedAt); err != nil || completedAt != 1 {
		t.Fatalf("another source's completion changed: %d %v", completedAt, err)
	}
	if u, err := d.ReportedUsage(ctx, "first", keyedA); err != nil || u == nil || u.Used != 5 {
		t.Fatalf("usage not moved: %+v %v", u, err)
	}
	if u, err := d.ReportedUsage(ctx, "first", keyedB); err != nil || u == nil || u.Used != 60 {
		t.Fatalf("newer Ocman-keyed usage replaced: %+v %v", u, err)
	}
	if plans, err := d.SessionPlans(ctx, "first", keyedA); err != nil || len(plans) != 1 || plans[0].Markdown != "old" {
		t.Fatalf("plan not moved: %+v %v", plans, err)
	}
	if entries, err := d.SessionCompactions(ctx, "first", keyedA); err != nil || len(entries) != 1 || entries[0].ID != "c1" {
		t.Fatalf("compaction not moved: %+v %v", entries, err)
	}
	if u, err := d.ReportedUsage(ctx, "first", "orphan"); err != nil || u == nil || u.Used != 7 {
		t.Fatalf("unmapped native row dropped: %+v %v", u, err)
	}
	keyedOrphan := "ocm_00000000-0000-4000-8000-00000000000c"
	if err := d.RekeySessionObservations(ctx, "first", map[string]string{"orphan": keyedOrphan}); err != nil {
		t.Fatal(err)
	}
	if u, err := d.ReportedUsage(ctx, "first", keyedOrphan); err != nil || u == nil || u.Used != 7 {
		t.Fatalf("late mapping lost usage: %+v %v", u, err)
	}
	for _, bad := range []map[string]string{{"": keyedA}, {keyedA: keyedB}, {"native": "native"}} {
		if err := d.RekeySessionObservations(ctx, "first", bad); err == nil {
			t.Fatalf("invalid rekey accepted: %v", bad)
		}
	}
	// New writes are keyed by the Ocman ID directly.
	if _, err := d.RecordSessionPlan(ctx, "first", keyedB, sessionplan.Change{Plan: sessionplan.Plan{ID: "p", Kind: "markdown", Markdown: "new"}, ObservedAt: 5}); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordCompaction(ctx, "first", keyedB, sessioncompaction.Patch{ID: "c2", ObservedAt: 5}); err != nil {
		t.Fatal(err)
	}
	if natives, err := d.UnkeyedSessionObservations(ctx, "first"); err != nil || len(natives) != 0 {
		t.Fatalf("native keys remain: %v %v", natives, err)
	}
}
