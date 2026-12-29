package state

import (
	"context"
	"encoding/json"
)

// SessionCreators reads provenance for a displayed page in one query. Explicit
// compound keys prevent a remote session from borrowing local provenance.
func (d *DB) SessionCreators(ctx context.Context, keys []Key) (map[Key]SessionCreator, error) {
	if len(keys) == 0 {
		return make(map[Key]SessionCreator), nil
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	return queryMap(ctx, d.reader(), func(s rowScanner) (Key, SessionCreator, error) {
		var c SessionCreator
		err := s.Scan(&c.Platform, &c.SessionID, &c.CreatorPlatform, &c.CreatorSessionID, &c.CreatorOrigin, &c.CreatedAt)
		return Key{Platform: c.Platform, SessionID: c.SessionID}, c, err
	}, `SELECT c.platform, c.session_id, c.creator_platform, c.creator_session_id, c.creator_origin, c.created_at
		FROM json_each(?) k JOIN session_creator c
		ON c.platform=json_extract(k.value, '$.Platform') AND c.session_id=json_extract(k.value, '$.SessionID')`, string(raw))
}
