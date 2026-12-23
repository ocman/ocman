package state

import (
	"context"
	"encoding/json"
)

// SidebarFlags is the hub's display state for the rows it was read for.
type SidebarFlags struct {
	Seen                      map[Key]SeenSessionState
	Pinned, Archived, Snoozed map[Key]int64
	Projects                  map[ProjectKey]int64
	Mode                      string
}

// CROSS JOIN pins the requested keys as the driver, so each table is read by
// primary key and never scanned.
const sidebarFlagsSQL = `WITH k(platform,session_id) AS MATERIALIZED (
	  SELECT json_extract(value,'$.Platform'),json_extract(value,'$.SessionID') FROM json_each(?))
	 SELECT 'seen',s.platform,s.session_id,s.session_time_updated,s.interrupted,'' FROM k CROSS JOIN seen_session s
	  ON s.platform=k.platform AND s.session_id=k.session_id
	 UNION ALL SELECT 'pin',p.platform,p.session_id,p.pinned_at,0,'' FROM k CROSS JOIN pinned_session p
	  ON p.platform=k.platform AND p.session_id=k.session_id
	 UNION ALL SELECT 'archive',a.platform,a.session_id,a.session_time_updated,a.snoozed_until,'' FROM k CROSS JOIN archived_session a
	  ON a.platform=k.platform AND a.session_id=k.session_id
	 UNION ALL SELECT 'project',a.remote_id,a.project_root,a.archived_at,0,'' FROM json_each(?) j CROSS JOIN archived_project a
	  ON a.remote_id=json_extract(j.value,'$.RemoteID') AND a.project_root=json_extract(j.value,'$.Root')
	 UNION ALL SELECT 'mode','','',0,0,value FROM setting WHERE key='session.archive_resurface'`

// SidebarFlags reads the display state of the given sessions and projects in
// one statement, so a row never mixes flags from before and after a change.
func (d *DB) SidebarFlags(ctx context.Context, keys []Key, projects []ProjectKey) (SidebarFlags, error) {
	f := SidebarFlags{Seen: map[Key]SeenSessionState{}, Pinned: map[Key]int64{}, Archived: map[Key]int64{}, Snoozed: map[Key]int64{}, Projects: map[ProjectKey]int64{}, Mode: "halt"}
	rawKeys, err := json.Marshal(keys)
	if err != nil {
		return f, err
	}
	rawProjects, err := json.Marshal(projects)
	if err != nil {
		return f, err
	}
	rows, err := d.reader().QueryContext(ctx, sidebarFlagsSQL, string(rawKeys), string(rawProjects))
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
			if b > 0 {
				f.Snoozed[key] = b
			}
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

const sidebarStickySQL = `SELECT platform,session_id FROM pinned_session
	 UNION SELECT platform,session_id FROM archived_session WHERE snoozed_until > 0`

// SidebarSticky returns the pinned and snoozed sessions, which owners must
// return however old they are. Both sets are sparse and need no page first.
func (d *DB) SidebarSticky(ctx context.Context) (map[Key]bool, error) {
	return queryMap(ctx, d.reader(), func(s rowScanner) (Key, bool, error) {
		var key Key
		err := s.Scan(&key.Platform, &key.SessionID)
		return key, true, err
	}, sidebarStickySQL)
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
