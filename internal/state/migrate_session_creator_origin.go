package state

import "database/sql"

// v147 records the origin of each session creator, so clients can tell a
// plugin's own launches from user-started children. Older links stay empty.
func migrateSessionCreatorOrigin(tx *sql.Tx) error {
	return addColumnIfMissing(tx, "session_creator", "creator_origin", "TEXT NOT NULL DEFAULT ''")
}
