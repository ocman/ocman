package state

import (
	"context"
	"encoding/json"
)

type ArchivedSession struct {
	Key
	ArchivedAt, TimeUpdated, SnoozedUntil int64
}

// ArchivedSessionRecords includes real archive timestamps, not just the
// resurface watermark. Snoozing alone must never authorize checkout deletion.
func (d *DB) ArchivedSessionRecords(ctx context.Context) ([]ArchivedSession, error) {
	return d.archivedSessionRecords(ctx, `SELECT platform, session_id, archived_at,
		session_time_updated, snoozed_until FROM archived_session`)
}

// ArchivedSessionRecordsFor is ArchivedSessionRecords limited to the given
// sessions, without reading the rest of the archive history.
func (d *DB) ArchivedSessionRecordsFor(ctx context.Context, keys []Key) ([]ArchivedSession, error) {
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	return d.archivedSessionRecords(ctx, `SELECT a.platform, a.session_id, a.archived_at,
		a.session_time_updated, a.snoozed_until
		FROM json_each(?) k CROSS JOIN archived_session a
		ON a.platform = json_extract(k.value, '$.Platform') AND a.session_id = json_extract(k.value, '$.SessionID')`, string(raw))
}

func (d *DB) archivedSessionRecords(ctx context.Context, query string, args ...any) ([]ArchivedSession, error) {
	rows, err := d.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ArchivedSession
	for rows.Next() {
		var v ArchivedSession
		if err := rows.Scan(&v.Platform, &v.SessionID, &v.ArchivedAt, &v.TimeUpdated, &v.SnoozedUntil); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
