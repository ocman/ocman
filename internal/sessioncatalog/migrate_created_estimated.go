package sessioncatalog

import "database/sql"

// migrateCreatedEstimated marks discovery times stored as creation times. An
// earlier import is recognizable only while nothing rewrote its row since: a
// native creation time never equals the time of the import.
func migrateCreatedEstimated(tx *sql.Tx) error {
	_, err := tx.Exec(`ALTER TABLE session_catalog ADD COLUMN created_estimated INTEGER NOT NULL DEFAULT 0 CHECK(created_estimated IN (0,1));
		UPDATE session_catalog SET created_estimated=1 WHERE origin='external' AND created_at=updated_at`)
	return err
}
