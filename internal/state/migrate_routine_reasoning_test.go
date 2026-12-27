package state

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestRoutineReasoningMigrationKeepsRoutinesAndSnapshots(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrateTo(raw, 145); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`INSERT INTO routine (id, name, prompt, directory, remote_id, model, schedule_kind, schedule_config_json, permission_rules_json, next_due_at, enabled, deleted, delete_after_success, created_at, updated_at, deleted_at)
		VALUES ('old', 'Old', 'go', '/repo', 'local', 'p/m', 'none', '{}', '[]', 0, 1, 0, 0, 1, 1, 0)`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	routine, err := d.GetRoutine(t.Context(), "old")
	if err != nil || routine.Model != "p/m" || routine.Reasoning != "" {
		t.Fatalf("migrated routine = %+v, %v", routine, err)
	}
	routine.Reasoning = "high"
	if err := d.UpdateRoutine(t.Context(), routine); err != nil {
		t.Fatal(err)
	}
	run, claimed, err := d.ClaimRoutineRun(t.Context(), RoutineRun{ID: "run", RoutineID: "old", Trigger: "manual", State: "running", OccurrenceAt: 1, CreatedAt: 1})
	if err != nil || !claimed || run.Reasoning != "high" {
		t.Fatalf("run = %+v, claimed=%v, %v", run, claimed, err)
	}
	if _, err := d.db.Exec(`UPDATE routine_run SET reasoning = 'low' WHERE id = 'run'`); err == nil {
		t.Fatal("run reasoning snapshot is mutable")
	}
}
