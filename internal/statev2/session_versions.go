package statev2

import (
	"context"
	"encoding/json"
)

// SessionVersion identifies the stored content of one session. Every committed
// change to its messages or parts advances Revision.
type SessionVersion struct {
	Revision, UpdatedAt int64
}

// SessionVersions reads the versions of the given sessions in one query,
// without their metadata. It leaves out sessions that are not stored, whose
// source is gone, or whose ID more than one instance uses.
func (d *DB) SessionVersions(ctx context.Context, ids []string) (map[string]SessionVersion, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := d.reader().QueryContext(ctx, `SELECT id,MAX(revision),MAX(updated_at) FROM session
		WHERE id IN (SELECT value FROM json_each(?)) GROUP BY id HAVING COUNT(*)=1 AND MAX(source_deleted)=0`, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := make(map[string]SessionVersion, len(ids))
	for rows.Next() {
		var id string
		var v SessionVersion
		if err := rows.Scan(&id, &v.Revision, &v.UpdatedAt); err != nil {
			return nil, err
		}
		versions[id] = v
	}
	return versions, rows.Err()
}
