package state

import (
	"reflect"
	"testing"
)

func TestAnalyticsOverviewCounts(t *testing.T) {
	db := openTestStateDB(t)

	statements := []string{
		`INSERT INTO routine (id, name, prompt, directory, remote_id, schedule_kind, schedule_config_json, enabled, deleted, created_at, updated_at, deleted_at) VALUES
			('active', 'Active', '', '/repo', 'local', 'manual', '{}', 0, 0, 1, 1, 0),
			('deleted', 'Deleted', '', '/repo', 'local', 'manual', '{}', 0, 1, 1, 2, 2)`,
		`INSERT INTO routine_run (id, routine_id, routine_updated_at, routine_name, prompt, directory, remote_id, trigger, state, occurrence_at, created_at) VALUES
			('run-1', 'active', 1, 'Active', '', '/repo', 'local', 'manual', 'running', 1, 1),
			('run-2', 'active', 1, 'Active', '', '/repo', 'local', 'manual', 'done', 2, 2),
			('run-3', 'deleted', 2, 'Deleted', '', '/repo', 'local', 'manual', 'done', 3, 3)`,
	}
	for _, statement := range statements {
		if _, err := db.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}

	got, err := db.AnalyticsOverviewCounts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := AnalyticsOverviewCounts{
		TotalRoutines:       1,
		RoutineRunsByStatus: map[string]int{"done": 2, "running": 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("counts = %#v, want %#v", got, want)
	}
}
