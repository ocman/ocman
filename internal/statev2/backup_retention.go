package statev2

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type migrationCopy struct {
	path    string
	info    os.FileInfo
	version int
	stamp   int64
}

// RotateBackups verifies the newest snapshot on its own read-only connection.
// Never use the active store's writer or follow symlinks for this work.
func (d *DB) RotateBackups(ctx context.Context, now time.Time) error {
	dir, base := filepath.Split(d.path)
	// Only the r prefix opts into rotation. Legacy v snapshots remain operator-owned.
	pattern := regexp.MustCompile(`^` + regexp.QuoteMeta(strings.TrimSuffix(base, ".db")) + `\.backup-r([0-9]+)-([0-9]{13})\.db$`)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var newest migrationCopy
	var old []migrationCopy
	for _, e := range entries {
		m := pattern.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		v, err := strconv.Atoi(m[1])
		if err != nil || v < 5 || v > len(migrations) {
			continue
		}
		stamp, _ := strconv.ParseInt(m[2], 10, 64)
		c := migrationCopy{filepath.Join(dir, e.Name()), info, v, stamp}
		if stamp > newest.stamp {
			newest = c
		}
		cutoff := now.Add(-7 * 24 * time.Hour)
		if stamp < cutoff.UnixMilli() && info.ModTime().Before(cutoff) {
			old = append(old, c)
		}
	}
	verified := false
	for _, c := range old {
		if c.stamp >= newest.stamp || c.version > newest.version {
			continue
		}
		if !verified {
			if err := newest.verify(ctx, true); err != nil {
				return err
			}
			verified = true
		}
		if err := c.verify(ctx, false); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !newest.unchanged() || !c.unchanged() {
			return fmt.Errorf("conversation backup changed during verification")
		}
		if err := os.Remove(c.path); err != nil {
			return err
		}
	}
	return nil
}

func (c migrationCopy) unchanged() bool {
	info, err := os.Lstat(c.path)
	if err != nil || !os.SameFile(info, c.info) || !info.ModTime().Equal(c.info.ModTime()) || info.Size() != c.info.Size() {
		return false
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(c.path + suffix); !os.IsNotExist(err) {
			return false
		}
	}
	return true
}

func (c migrationCopy) verify(ctx context.Context, check bool) error {
	u := url.URL{Scheme: "file", Path: c.path, RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	var app, v int
	if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
		return err
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if app != applicationID || v != c.version {
		return fmt.Errorf("unexpected conversation backup identity: %s", c.path)
	}
	if check {
		var status string
		if err := db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&status); err != nil {
			return err
		}
		if status != "ok" {
			return fmt.Errorf("conversation backup failed quick check: %s", c.path)
		}
	}
	return nil
}
