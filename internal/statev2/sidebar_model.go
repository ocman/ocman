package statev2

import (
	"context"
	"database/sql"
)

// sidebarLastModel is the latest visible assistant model as "provider/model",
// or the bare model when the platform records no provider.
const sidebarLastModel = `COALESCE((SELECT CASE WHEN m.provider<>'' THEN m.provider||'/'||m.model ELSE m.model END
 FROM message m WHERE m.instance_id=s.instance_id AND m.session_id=s.id AND m.source_deleted=0 AND m.conversation_visible=1
 AND m.role='assistant' AND m.model<>'' ORDER BY m.position DESC,m.id DESC LIMIT 1),'')`

const sidebarModelInsert = `INSERT OR REPLACE INTO session_sidebar_model
 SELECT instance_id,id,model FROM (SELECT s.instance_id,s.id,` + sidebarLastModel + ` AS model FROM session s`

// Browsing shows the model a session used last without loading its messages.
// The sparse table keeps the migration idempotent and omits model-less rows.
const sidebarModelSchema = `
CREATE TABLE IF NOT EXISTS session_sidebar_model (
 instance_id TEXT NOT NULL,session_id TEXT NOT NULL,last_model TEXT NOT NULL CHECK(last_model<>''),
 PRIMARY KEY(instance_id,session_id),
 FOREIGN KEY(instance_id,session_id) REFERENCES session(instance_id,id) ON DELETE CASCADE
) WITHOUT ROWID;
` + sidebarModelInsert + `) WHERE model<>'';
`

func refreshSidebarModel(ctx context.Context, tx *sql.Tx, key Key) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_sidebar_model WHERE instance_id=? AND session_id=?`, key.InstanceID, key.SessionID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, sidebarModelInsert+` WHERE s.instance_id=? AND s.id=?) WHERE model<>''`, key.InstanceID, key.SessionID)
	return err
}
