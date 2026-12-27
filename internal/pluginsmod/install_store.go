package pluginsmod

import (
	"context"
	"database/sql"
)

func migratePluginSource(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE plugin_source (
		plugin_id TEXT PRIMARY KEY,
		url TEXT NOT NULL,
		method TEXT NOT NULL,
		version TEXT NOT NULL,
		commit_id TEXT NOT NULL,
		checksum TEXT NOT NULL,
		installed_at INTEGER NOT NULL
	)`)
	return err
}

// pluginSource records where ocman installed a plugin from. Plugins placed in
// the directory by hand have none.
type pluginSource struct {
	PluginID    string `json:"pluginId"`
	URL         string `json:"source"`
	Method      string `json:"method"`
	Version     string `json:"version"`
	Commit      string `json:"commit"`
	Checksum    string `json:"checksum"`
	InstalledAt int64  `json:"installedAt"` // unix milliseconds
}

func (d *Store) savePluginSource(ctx context.Context, s pluginSource) error {
	_, err := d.db.ExecContext(ctx, `INSERT OR REPLACE INTO plugin_source(plugin_id,url,method,version,commit_id,checksum,installed_at)
		VALUES(?,?,?,?,?,?,?)`, s.PluginID, s.URL, s.Method, s.Version, s.Commit, s.Checksum, s.InstalledAt)
	return err
}

func (d *Store) deletePluginSource(ctx context.Context, id string) error {
	_, err := d.db.ExecContext(ctx, `DELETE FROM plugin_source WHERE plugin_id=?`, id)
	return err
}

func (d *Store) pluginSources(ctx context.Context) ([]pluginSource, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT plugin_id,url,method,version,commit_id,checksum,installed_at FROM plugin_source ORDER BY plugin_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []pluginSource{}
	for rows.Next() {
		var s pluginSource
		if err := rows.Scan(&s.PluginID, &s.URL, &s.Method, &s.Version, &s.Commit, &s.Checksum, &s.InstalledAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
