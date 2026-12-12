package state

import (
	"context"
	"encoding/json"
)

// SidebarFlags is the hub's display state for remote rows. One query reads
// only preference tables, never conversations, summaries or platform state.
type SidebarFlags struct {
	Seen                      map[Key]SeenSessionState
	Pinned, Archived, Snoozed map[Key]int64
	Projects                  map[ProjectKey]int64
	Mode                      string
}

func (d *DB) SidebarFlags(ctx context.Context) (SidebarFlags, error) {
	f := SidebarFlags{Seen: map[Key]SeenSessionState{}, Pinned: map[Key]int64{}, Archived: map[Key]int64{}, Snoozed: map[Key]int64{}, Projects: map[ProjectKey]int64{}, Mode: "halt"}
	rows, err := d.reader().QueryContext(ctx, `SELECT 'seen',platform,session_id,session_time_updated,interrupted,'' FROM seen_session
	 UNION ALL SELECT 'pin',platform,session_id,pinned_at,0,'' FROM pinned_session
	 UNION ALL SELECT 'archive',platform,session_id,session_time_updated,snoozed_until,'' FROM archived_session
	 UNION ALL SELECT 'project',remote_id,project_root,archived_at,0,'' FROM archived_project
	 UNION ALL SELECT 'mode','','',0,0,value FROM setting WHERE key='session.archive_resurface'`)
	if err != nil {
		return f, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, platform, id, value string
		var a, b int64
		if err := rows.Scan(&kind, &platform, &id, &a, &b, &value); err != nil {
			return f, err
		}
		key := Key{Platform: platform, SessionID: id}
		switch kind {
		case "seen":
			f.Seen[key] = SeenSessionState{TimeUpdated: a, Interrupted: b != 0}
		case "pin":
			f.Pinned[key] = a
		case "archive":
			f.Archived[key] = a
			f.Snoozed[key] = b
		case "project":
			f.Projects[ProjectKey{RemoteID: platform, Root: id}] = a
		case "mode":
			f.Mode = value
		}
	}
	if err := rows.Err(); err != nil {
		return f, err
	}
	f.Mode, err = d.archiveResurfaceMode(ctx, f.Mode)
	return f, err
}

// SidebarArchives reads only archive preferences for the watched rows. Reading
// every seen/pin/project preference to hold a handful of PR watches is O(history).
func (d *DB) SidebarArchives(ctx context.Context, keys []Key) (map[Key]int64, string, error) {
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, "", err
	}
	rows, err := d.reader().QueryContext(ctx, `SELECT a.platform,a.session_id,a.session_time_updated,''
	 FROM json_each(?) k CROSS JOIN archived_session a
	 ON a.platform=json_extract(k.value,'$.Platform') AND a.session_id=json_extract(k.value,'$.SessionID')
	 UNION ALL SELECT '','',0,value FROM setting WHERE key='session.archive_resurface'`, string(raw))
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	archives, mode := map[Key]int64{}, "halt"
	for rows.Next() {
		var key Key
		var at int64
		var value string
		if err := rows.Scan(&key.Platform, &key.SessionID, &at, &value); err != nil {
			return nil, "", err
		}
		if key.Platform == "" && key.SessionID == "" {
			mode = value
		} else {
			archives[key] = at
		}
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	mode, err = d.archiveResurfaceMode(ctx, mode)
	return archives, mode, err
}

func (d *DB) archiveResurfaceMode(ctx context.Context, current string) (string, error) {
	config := d.fileConfig.Load()
	if config == nil {
		return current, nil
	}
	value, ok, err := config.get(ctx, "session.archive_resurface")
	if err != nil {
		return "", err
	}
	if ok {
		return value, nil
	}
	return "halt", nil
}
