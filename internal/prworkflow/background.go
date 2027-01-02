package prworkflow

import (
	"context"

	"github.com/ocman/ocman/internal/state"
)

// The WHERE must stay the predicate of the index made by indexBackgroundLinks,
// or SQLite stops using it and parses the payload of every saved link.
const backgroundCountsSQL = `SELECT COALESCE(MAX(json_extract(payload, '$.platform')), ''), session_id, COUNT(*) FROM session_pull_request
	WHERE json_extract(payload, '$.watching') = 1 OR (COALESCE(json_extract(payload, '$.Pending'), '') <> ''
	AND COALESCE(json_extract(payload, '$.pr.status'), '') NOT IN ('merged', 'closed'))
	GROUP BY session_id`

// BackgroundCounts includes active watches and nonterminal updates awaiting delivery.
// A merged or closed PR must not keep its session in progress for a queued notice.
// Watches are owned by the same instance as their session. Legacy hub rows are
// transferred by the PR workflow before polling resumes. Each count is keyed
// by the platform its conversation is active on now.
func (m *Module) BackgroundCounts(ctx context.Context) (map[state.Key]int, error) {
	counts := map[state.Key]int{}
	if m.d.DB == nil {
		return counts, nil
	}
	rows, err := m.d.DB.ReadOnlySQL().QueryContext(ctx, backgroundCountsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var links []Link
	var found []int
	for rows.Next() {
		var l Link
		var count int
		if err := rows.Scan(&l.Platform, &l.SessionID, &count); err != nil {
			return nil, err
		}
		links, found = append(links, l), append(found, count)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Resolve platforms after the rows are closed: the lookups read the same database.
	current, err := m.currentPlatforms(ctx, links)
	if err != nil {
		return nil, err
	}
	for i, l := range links {
		counts[state.Key{Platform: current[i], SessionID: l.SessionID}] = found[i]
	}
	return counts, nil
}
