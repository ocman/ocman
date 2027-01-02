package statev2

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

const nativeParent = `CASE WHEN COALESCE(json_extract(s.extensions,'$.SourceChild'),1)=0 THEN '' ELSE s.parent_id END`

// SessionParents maps every session of an instance that its source still has to
// its native parent, or "" for none.
func (d *DB) SessionParents(ctx context.Context, instance string) (map[string]string, error) {
	if instance == "" {
		return nil, fmt.Errorf("statev2: session instance is required")
	}
	rows, err := d.reader().QueryContext(ctx, `SELECT s.id,`+nativeParent+` FROM session s WHERE s.instance_id=? AND s.source_deleted=0`, instance)
	if err != nil {
		return nil, err
	}
	return scanParents(rows)
}

const sessionAncestry = `WITH RECURSIVE up(id,parent) AS (
		SELECT s.id,` + nativeParent + ` FROM json_each(?2) j CROSS JOIN session s ON s.instance_id=?1 AND s.id=j.value WHERE s.source_deleted=0
		UNION SELECT s.id,` + nativeParent + ` FROM up CROSS JOIN session s ON s.instance_id=?1 AND s.id=up.parent WHERE s.source_deleted=0
		) SELECT id,parent FROM up`

// SessionAncestry is the part of SessionParents that the given sessions and their
// ancestors take up. An ID that SessionParents would not hold is absent here too.
func (d *DB) SessionAncestry(ctx context.Context, instance string, ids []string) (map[string]string, error) {
	if instance == "" {
		return nil, fmt.Errorf("statev2: session instance is required")
	}
	if len(ids) == 0 {
		return map[string]string{}, ctx.Err()
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := d.reader().QueryContext(ctx, sessionAncestry, instance, string(raw))
	if err != nil {
		return nil, err
	}
	return scanParents(rows)
}

func scanParents(rows *sql.Rows) (map[string]string, error) {
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, parent string
		if err := rows.Scan(&id, &parent); err != nil {
			return nil, err
		}
		out[id] = parent
	}
	return out, rows.Err()
}

func (d *DB) Descendants(ctx context.Context, key Key) ([]string, error) {
	if key.InstanceID == "" || key.SessionID == "" {
		return nil, fmt.Errorf("statev2: session key is required")
	}
	rows, err := d.reader().QueryContext(ctx, `WITH RECURSIVE children(id) AS (
		SELECT id FROM session WHERE instance_id=? AND id=?
		UNION SELECT s.id FROM session s JOIN children c ON s.parent_id=c.id WHERE s.instance_id=? AND s.source_deleted=0 AND COALESCE(json_extract(s.extensions,'$.SourceChild'),1)!=0
		) SELECT id FROM children ORDER BY (id=?) DESC,id`, key.InstanceID, key.SessionID, key.InstanceID, key.SessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SessionActivity is the newest update of a session or its direct native
// children. Zero means the session is not stored.
func (d *DB) SessionActivity(ctx context.Context, key Key) (int64, error) {
	if key.InstanceID == "" || key.SessionID == "" {
		return 0, fmt.Errorf("statev2: session key is required")
	}
	var at int64
	err := d.reader().QueryRowContext(ctx, `SELECT COALESCE(max(updated_at),0) FROM (
		SELECT updated_at FROM session WHERE instance_id=? AND id=?
		UNION ALL SELECT updated_at FROM session WHERE instance_id=? AND parent_id=? AND source_deleted=0
			AND COALESCE(json_extract(extensions,'$.SourceChild'),1)!=0)`,
		key.InstanceID, key.SessionID, key.InstanceID, key.SessionID).Scan(&at)
	return at, err
}
