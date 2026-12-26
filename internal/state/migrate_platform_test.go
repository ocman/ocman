package state

import (
	"testing"
)

func TestPlatformMigrationPinsExistingOpenCodeWork(t *testing.T) {
	path := t.TempDir() + "/state.db"
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRoutine(t.Context(), Routine{ID: "existing", Name: "Existing", Directory: "/repo", SessionMode: "reuse", SessionID: "old-session"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec(`INSERT INTO factory_project (path, created_at) VALUES ('/repo', 1);
		INSERT INTO factory_epic (id, project_path, status, goal, created_at, updated_at, platform)
		VALUES ('epic', '/repo', 'open', 'Existing work', 1, 1, '');
		INSERT INTO factory_attempt (id, epic_id, work_item_id, sequence, phase, frozen_policy_json, created_at, updated_at)
		VALUES ('attempt', 'epic', 'plan', 1, 'prepared', '{}', 1, 1); DELETE FROM schema_version WHERE version > 111`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	routine, err := db.GetRoutine(t.Context(), "existing")
	if err != nil || routine.Platform != "opencode" || routine.SessionID != "old-session" {
		t.Fatalf("legacy routine = %+v, %v", routine, err)
	}
	var platform string
	if err := db.db.QueryRow("SELECT platform FROM factory_epic WHERE id = 'epic'").Scan(&platform); err != nil || platform != "opencode" {
		t.Fatalf("legacy epic platform = %q, %v", platform, err)
	}
	if err := db.db.QueryRow("SELECT json_extract(frozen_policy_json, '$.platform') FROM factory_attempt WHERE id = 'attempt'").Scan(&platform); err != nil || platform != "opencode" {
		t.Fatalf("legacy attempt platform = %q, %v", platform, err)
	}
}
