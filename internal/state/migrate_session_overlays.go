package state

import "database/sql"

// v137 indexes the routine and Factory session overlays by session identity.
// The session list no longer scans every retained run/attempt to tag one
// page: it probes these partial indexes for the identities it shows, and the
// newest run/attempt per identity is selected in SQLite with an index-backed
// `ORDER BY created_at DESC, row|id DESC LIMIT 1` walk. The routine key stops
// at created_at so the implicit rowid tail reproduces that order exactly
// (created_at ties resolve to the later insertion); the attempt key adds id,
// which is its own tiebreaker. Rows the overlay queries can never use
// (unlinked runs, "existing"-mode runs, attempts without a session) stay out
// of the indexes entirely.
func migrateSessionOverlayIndexes(tx *sql.Tx) error {
	for _, index := range []struct{ table, ddl string }{
		{"routine_run", `CREATE INDEX IF NOT EXISTS routine_run_session_overlay_idx ON routine_run (
			platform, session_id, created_at
		) WHERE session_id != '' AND session_mode != 'existing'`},
		{"factory_attempt", `CREATE INDEX IF NOT EXISTS factory_attempt_session_overlay_idx ON factory_attempt (
			session_platform, session_id, created_at, id
		) WHERE session_id <> ''`},
	} {
		// Older repaired/stamped databases may not contain the feature table.
		// Follow the core migration convention of preserving that state.
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)`, index.table).Scan(&exists); err != nil {
			return err
		}
		if exists {
			if _, err := tx.Exec(index.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}
