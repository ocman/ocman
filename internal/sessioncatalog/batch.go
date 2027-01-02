package sessioncatalog

import (
	"context"
	"encoding/json"
)

// GetMany reads exact canonical identities in one indexed query. Missing IDs
// are omitted. Callers must validate ownership and publication just as for Get.
func (s *Store) GetMany(ctx context.Context, ids []string) (map[string]Session, error) {
	out := make(map[string]Session, len(ids))
	if len(ids) == 0 {
		return out, ctx.Err()
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, `SELECT `+columns+` FROM session_catalog
		WHERE id IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		row, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out[row.ID] = row
	}
	return out, rows.Err()
}

// FindBindings reads the bindings of many native IDs in one source in one
// indexed query, keyed by native ID. Unbound IDs are omitted, so callers can
// send only those through the discovery path that FindBinding misses take.
func (s *Store) FindBindings(ctx context.Context, source Source, nativeIDs []string) (map[string]Session, error) {
	if !nonempty(source.OwnerID) || !nonempty(source.Platform) || !nonempty(source.SourceKey) {
		return nil, ErrInvalid
	}
	out := make(map[string]Session, len(nativeIDs))
	if len(nativeIDs) == 0 {
		return out, ctx.Err()
	}
	raw, err := json.Marshal(nativeIDs)
	if err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, `SELECT `+columns+` FROM session_catalog
		WHERE owner_id=? AND platform=? AND source_key=? AND native_id<>''
			AND native_id IN (SELECT value FROM json_each(?))`, source.OwnerID, source.Platform, source.SourceKey, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		row, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out[row.NativeID] = row
	}
	return out, rows.Err()
}

// BoundElsewhere returns the published sessions among ids that belong to another
// source. Unknown, purged and unfinished identities are not reported.
func (s *Store) BoundElsewhere(ctx context.Context, source Source, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, ctx.Err()
	}
	if !nonempty(source.OwnerID) || !nonempty(source.Platform) || !nonempty(source.SourceKey) {
		return nil, ErrInvalid
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	// Comparing with the source's own index entries is several times faster than
	// looking up every identity. Only the remainder needs one.
	rows, err := s.read.QueryContext(ctx, `SELECT c.id FROM (SELECT value AS id FROM json_each(?1)
		EXCEPT SELECT id FROM session_catalog WHERE owner_id=?2 AND platform=?3 AND source_key=?4 AND native_id<>'') r
		CROSS JOIN session_catalog c ON c.id=r.id
		WHERE c.purged=0 AND c.creation_state=?5 AND (c.owner_id<>?2 OR c.platform<>?3 OR c.source_key<>?4)`,
		string(raw), source.OwnerID, source.Platform, source.SourceKey, Ready)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
