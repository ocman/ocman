package statev2

import (
	"context"
	"encoding/json"
)

// SessionsCreated reads when sessions started, by session ID, in Unix
// milliseconds. Sessions without a stored time are left out. Where a platform
// does not report the start, the stored time is an estimate: its earliest known
// activity or, without any, the import. Callers accept that as the start.
func (d *DB) SessionsCreated(ctx context.Context, ids []string) (map[string]int64, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	// Driven by instance, so every ID is a primary key lookup.
	rows, err := d.reader().QueryContext(ctx, `SELECT s.id,min(s.created_at) FROM instance i
		CROSS JOIN (SELECT DISTINCT value AS id FROM json_each(?)) w
		CROSS JOIN session s ON s.instance_id=i.id AND s.id=w.id
		WHERE s.created_at>0 GROUP BY s.id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	created := map[string]int64{}
	for rows.Next() {
		var id string
		var at int64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		created[id] = at
	}
	return created, rows.Err()
}
