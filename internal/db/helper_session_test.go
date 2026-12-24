package db

import (
	"database/sql"
	"testing"

	"github.com/ocman/ocman/internal/platforms/opencode/apiv2"
)

// A helper session exists natively for the length of one side question. No
// reader of the native database may see it, whatever its title says.
func TestHelperSessionsAreInvisible(t *testing.T) {
	path := writeV2DB(t)
	w, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	helper := ocv2.HelperSessionPrefix + "0001"
	for _, q := range []string{
		`INSERT INTO session_v2 (id, project_id, directory, title, time_created, time_updated) VALUES ('` + helper + `', 'p1', '/proj', 'An ordinary title', 1, 9)`,
		`INSERT INTO session_message VALUES ('msg_h', '` + helper + `', 'user', 1, 1, 1, '{"text":"secret question","time":{"created":1}}')`,
		`CREATE TABLE event_sequence (aggregate_id TEXT PRIMARY KEY, seq INTEGER NOT NULL)`,
		`INSERT INTO event_sequence VALUES ('ses_a', 1), ('` + helper + `', 2)`,
	} {
		if _, err := w.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	w.Close()
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	sessions, err := d.GetSessions(t.Context(), "", 0)
	if err != nil || len(sessions) != 2 {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	inventory, err := d.HistoryInventory(t.Context())
	if err != nil || len(inventory) != 2 {
		t.Fatalf("inventory = %+v, %v", inventory, err)
	}
	if seqs, err := d.HistorySequences(t.Context()); err != nil || len(seqs) != 1 {
		t.Fatalf("sequences = %v, %v", seqs, err)
	}
	for _, view := range []string{"session", "message", "part"} {
		column := "session_id"
		if view == "session" {
			column = "id"
		}
		var n int
		if err := d.db.QueryRow(`SELECT count(*) FROM ` + view + ` WHERE ` + column + ` = '` + helper + `'`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s shows %d helper rows, %v", view, n, err)
		}
	}
}
