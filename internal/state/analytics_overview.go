package state

import "context"

type AnalyticsOverviewCounts struct {
	TotalRoutines       int            `json:"totalRoutines"`
	RoutineRunsByStatus map[string]int `json:"routineRunsByStatus"`
}

func (d *DB) AnalyticsOverviewCounts(ctx context.Context) (AnalyticsOverviewCounts, error) {
	counts := AnalyticsOverviewCounts{
		RoutineRunsByStatus: map[string]int{},
	}
	rows, err := d.reader().QueryContext(ctx, `
		SELECT 'total_routines', '', count(*) FROM routine WHERE deleted = 0
		UNION ALL SELECT 'routine_runs', state, count(*) FROM routine_run GROUP BY state
	`)
	if err != nil {
		return counts, err
	}
	defer rows.Close()

	for rows.Next() {
		var metric, key string
		var count int
		if err := rows.Scan(&metric, &key, &count); err != nil {
			return counts, err
		}
		switch metric {
		case "total_routines":
			counts.TotalRoutines = count
		case "routine_runs":
			counts.RoutineRunsByStatus[key] = count
		}
	}
	return counts, rows.Err()
}
