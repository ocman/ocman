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
