package state

import "database/sql"

// v146 stores the reasoning effort chosen for a routine's model. Runs snapshot
// it, so the immutability trigger covers it too.
func migrateRoutineReasoning(tx *sql.Tx) error {
	for _, table := range []string{"routine", "routine_run"} {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)`, table).Scan(&exists); err != nil {
			return err
		} else if !exists {
			return nil
		}
		if err := addColumnIfMissing(tx, table, "reasoning", "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`
		DROP TRIGGER IF EXISTS routine_run_snapshot_immutable;
		CREATE TRIGGER routine_run_snapshot_immutable BEFORE UPDATE OF
			id, routine_id, routine_updated_at, routine_name, prompt, directory, remote_id, agent, model, reasoning, session_mode, target_session_id, trigger, occurrence_at, created_at ON routine_run
		BEGIN SELECT RAISE(ABORT, 'routine run snapshots are immutable'); END;
	`)
	return err
}
