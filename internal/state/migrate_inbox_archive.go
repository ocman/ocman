package state

import "database/sql"

// migrateArchivedInboxTimeIndex serves the Archived view, which lists the
// most recently archived items first.
func migrateArchivedInboxTimeIndex(tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='inbox_item')`).Scan(&exists); err != nil || !exists {
		return err
	}
	_, err := tx.Exec(`CREATE INDEX IF NOT EXISTS inbox_item_archived_time_idx ON inbox_item (archived_at DESC, id DESC) WHERE archived_at IS NOT NULL`)
	return err
}
