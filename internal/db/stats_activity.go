package db

import (
	"context"

	"github.com/ocman/ocman/internal/analyticsdata"
)

// GetHourlyActivity returns session counts per hour of day.
func (d *DB) GetHourlyActivity(ctx context.Context, since int64, dir string) ([]HourlyActivity, error) {
	return d.HourlyWindow(ctx, since, 0, dir)
}

func (d *DB) HourlyWindow(ctx context.Context, since, until int64, dir string) ([]HourlyActivity, error) {
	return d.HourlyOrigins(ctx, since, until, dir, nil)
}
func (d *DB) HourlyOrigins(ctx context.Context, since, until int64, dir string, resolve func(context.Context, [][3]string) (map[[3]string]string, error)) ([]HourlyActivity, error) {
	query := `SELECT cast(strftime('%H', s.time_created / 1000, 'unixepoch', 'localtime') as integer), s.is_subagent,i.owner_id,i.platform,s.id
		FROM session s JOIN instance i ON i.id=s.instance_id WHERE i.platform<>? AND (? <= 0 OR s.time_created >= ?)`
	args := []interface{}{analyticsdata.HelperPlatform, since, since}
	if until > 0 {
		query += ` AND s.time_created<?`
		args = append(args, until)
	}
	if clause, values := directoryWhere(dir); clause != "" {
		query += ` AND ` + clause
		args = append(args, values...)
	}

	rows, err := d.reads().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]HourlyActivity, 24)
	for hour := range result {
		result[hour].Hour = hour
	}
	keys := make([][3]string, 0, 500)
	var hours []int
	flush := func() error {
		if len(keys) == 0 {
			return nil
		}
		origins, err := resolve(ctx, keys)
		if err != nil {
			return err
		}
		for i, key := range keys {
			switch origins[key] {
			case "user":
				result[hours[i]].Interactive++
			case "routine":
				result[hours[i]].Routines++
			}
		}
		keys = keys[:0]
		hours = hours[:0]
		return nil
	}
	for rows.Next() {
		var hour int
		var child bool
		var key [3]string
		if err := rows.Scan(&hour, &child, &key[0], &key[1], &key[2]); err != nil {
			return nil, err
		}
		result[hour].Sessions++
		if child {
			result[hour].Subagents++
		} else if resolve != nil {
			keys = append(keys, key)
			hours = append(hours, hour)
			if len(keys) == cap(keys) {
				if err := flush(); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, flush()
}
