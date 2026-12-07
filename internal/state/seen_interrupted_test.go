package state

import "testing"

func TestMigrateSeenInterruption(t *testing.T) {
	d := openTestStateDB(t)
	if err := d.MarkSessionSeen(t.Context(), "local", "s", 100); err != nil {
		t.Fatal(err)
	}
	if _, err := d.db.Exec(`ALTER TABLE seen_session DROP COLUMN interrupted; DELETE FROM schema_version WHERE version > 111`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrate(d.db); err != nil {
			t.Fatal(err)
		}
	}
	records, err := d.SeenSessionStates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := records[Key{"local", "s"}]; got != (SeenSessionState{100, false}) {
		t.Fatalf("existing read changed during upgrade: %+v", got)
	}
}
