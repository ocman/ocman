package sessionhandoff

import "context"

// PluginConversationIDs returns public roots and execution bindings for
// switched conversations that were originally created by a plugin.
func (m *Module) PluginConversationIDs(ctx context.Context) (map[string]bool, error) {
	if m.Store == nil {
		return nil, nil
	}
	rows, err := m.Store.ReadOnlySQL().QueryContext(ctx, `SELECT DISTINCT s.root, s.binding
		FROM session_segment s
		LEFT JOIN session_catalog c ON c.id=s.root
		LEFT JOIN session_remote_metadata r ON r.id=s.root
		WHERE COALESCE(r.origin,c.origin)='plugin'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[string]bool{}
	for rows.Next() {
		var root, binding string
		if err := rows.Scan(&root, &binding); err != nil {
			return nil, err
		}
		ids[root], ids[binding] = true, true
	}
	return ids, rows.Err()
}
