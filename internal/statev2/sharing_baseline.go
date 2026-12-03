package statev2

import "context"

// Freeze the latest terminal reply in transcript order at owner upgrade. A
// session with no terminal reply has an empty baseline, including new sessions.
const sharingBaselineSchema = `
CREATE TABLE IF NOT EXISTS sharing_baseline (
 instance_id TEXT NOT NULL, session_id TEXT NOT NULL, reply_id TEXT NOT NULL,
 PRIMARY KEY(instance_id,session_id),
 FOREIGN KEY(instance_id,session_id) REFERENCES session(instance_id,id) ON DELETE CASCADE
) WITHOUT ROWID;
INSERT OR IGNORE INTO sharing_baseline
SELECT instance_id, id, reply_id FROM (
 SELECT s.instance_id,s.id,(
  SELECT m.id FROM message m WHERE m.instance_id=s.instance_id AND m.session_id=s.id
   AND m.conversation_visible=1 AND m.role='assistant'
   AND COALESCE(json_extract(m.extensions,'$.metadata.summary'),json_extract(m.extensions,'$.summary'),0)=0
   AND (m.finish NOT IN ('','tool-calls','unknown') OR m.has_error=1)
  ORDER BY m.position DESC,m.id DESC LIMIT 1
 ) AS reply_id FROM session s
) WHERE reply_id IS NOT NULL;`

func (d *DB) SharingBaseline(ctx context.Context, key Key) (string, error) {
	var id string
	err := d.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT reply_id FROM sharing_baseline WHERE instance_id=? AND session_id=?),'')`, key.InstanceID, key.SessionID).Scan(&id)
	return id, err
}
