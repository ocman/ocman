package state

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"syscall"

	"github.com/ocman/ocman/internal/configfile"
)

// Some builds saved the setting in SQLite even with YAML enabled. Consume the
// legacy row only after YAML is authoritative, so removing the YAML key later
// restores the startup fallback without resurrecting the old value.
func (d *DB) importLegacyAutoApprove(ctx context.Context, file *configfile.File, doc *configfile.Document) (deferred bool, err error) {
	var value string
	err = d.reader().QueryRowContext(ctx, `SELECT value FROM setting WHERE key = ?`, AutoApproveDefaultSettingKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if value != "true" && value != "false" {
		return false, errors.New("saved auto-approve default must be true or false")
	}
	if _, explicit, err := doc.Get("settings", AutoApproveDefaultSettingKey); err != nil {
		return false, err
	} else if !explicit {
		if err := file.Update(func(latest *configfile.Document) error {
			if _, present, err := latest.Get("settings", AutoApproveDefaultSettingKey); err != nil || present {
				return err
			}
			return latest.Set("settings", AutoApproveDefaultSettingKey, value == "true")
		}); err != nil {
			if errors.Is(err, configfile.ErrReadOnly) || errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EROFS) {
				return true, nil
			}
			return false, err
		}
	}
	_, err = d.db.ExecContext(ctx, `UPDATE setting SET key = 'config.legacy_auto_approve_default' WHERE key = ?`, AutoApproveDefaultSettingKey)
	return false, err
}
