package sessioncatalog

import (
	"context"
	"encoding/json"
)

// AnalyticsOrigins resolves only exact owner-qualified public session references.
func (s *Store) AnalyticsOrigins(ctx context.Context, keys [][3]string) (map[[3]string]string, error) {
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, `WITH keys AS (SELECT json_extract(value,'$[0]') owner_id,json_extract(value,'$[1]') platform,json_extract(value,'$[2]') id FROM json_each(?))
 SELECT owner_id,platform,id,origin FROM keys JOIN session_catalog USING(owner_id,platform,id)
 UNION ALL SELECT owner_id,platform,id,origin FROM keys JOIN session_remote_metadata USING(owner_id,platform,id) WHERE purged=0`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[[3]string]string)
	for rows.Next() {
		var key [3]string
		var origin string
		if err := rows.Scan(&key[0], &key[1], &key[2], &origin); err != nil {
			return nil, err
		}
		result[key] = origin
	}
	return result, rows.Err()
}
