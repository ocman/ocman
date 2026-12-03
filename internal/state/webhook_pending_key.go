package state

import "database/sql"

// migrateWebhookPendingKey stages a rotation identity before its relay
// request goes out, so a timeout or restart between the relay committing
// the new recipient and ocman recording the reply cannot lose the private
// key the relay now encrypts deliveries to.
func migrateWebhookPendingKey(tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='webhook_inbox')`).Scan(&exists); err != nil || !exists {
		return err
	}
	return addColumnIfMissing(tx, "webhook_inbox", "pending_identity", "TEXT NOT NULL DEFAULT ''")
}
