package sessionmodels

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

// Schema keeps the last complete list of each platform account, so a picker has
// models to show after a restart and for a session or directory not read before.
var Schema = state.ModuleSchema{
	Module: "session-models",
	Tables: []string{"platform_model_list"},
	Migrations: []func(*sql.Tx) error{func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE platform_model_list (
 platform TEXT PRIMARY KEY NOT NULL, session_id TEXT NOT NULL, directory TEXT NOT NULL,
 fetched_at INTEGER NOT NULL, models TEXT NOT NULL) WITHOUT ROWID`)
		return err
	}},
}

// savedList is a platform's last complete list and what it was read for.
type savedList struct {
	key     Key
	fetched time.Time
	resp    *platforms.SessionModelsResponse
}

// staleTime marks a saved list whose platform must be asked again.
var staleTime = time.UnixMilli(0)

type store struct{ db *state.DB }

// load returns nil when nothing was saved for the platform.
func (s store) load(ctx context.Context, platform string) (*savedList, error) {
	if s.db == nil {
		return nil, nil
	}
	saved := savedList{key: Key{Platform: platform}}
	var fetched int64
	var models []byte
	err := s.db.ReadOnlySQL().QueryRowContext(ctx,
		`SELECT session_id,directory,fetched_at,models FROM platform_model_list WHERE platform=?`, platform).
		Scan(&saved.key.SessionID, &saved.key.Directory, &fetched, &models)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the saved model list: %w", err)
	}
	if err := json.Unmarshal(models, &saved.resp); err != nil {
		return nil, fmt.Errorf("decoding the saved model list: %w", err)
	}
	if saved.resp == nil {
		return nil, nil
	}
	saved.fetched = time.UnixMilli(fetched)
	return &saved, nil
}

// expire marks every saved list stale and keeps it.
func (s store) expire(ctx context.Context) error {
	if s.db == nil {
		return nil
	}
	_, err := s.db.SQL().ExecContext(ctx, `UPDATE platform_model_list SET fetched_at=? WHERE fetched_at<>?`, staleTime.UnixMilli(), staleTime.UnixMilli())
	return err
}

// save replaces the platform's list unless a newer one is already saved.
func (s store) save(ctx context.Context, k Key, fetched time.Time, resp *platforms.SessionModelsResponse) error {
	if s.db == nil {
		return nil
	}
	models, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("encoding the model list: %w", err)
	}
	_, err = s.db.SQL().ExecContext(ctx, `INSERT INTO platform_model_list(platform,session_id,directory,fetched_at,models) VALUES(?,?,?,?,?)
 ON CONFLICT(platform) DO UPDATE SET session_id=excluded.session_id,directory=excluded.directory,fetched_at=excluded.fetched_at,models=excluded.models
 WHERE excluded.fetched_at>=platform_model_list.fetched_at`, k.Platform, k.SessionID, k.Directory, fetched.UnixMilli(), string(models))
	if err != nil {
		return fmt.Errorf("saving the model list: %w", err)
	}
	return nil
}
