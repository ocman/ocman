package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"

	log "github.com/sirupsen/logrus"
)

// retainedBackups is how many automatic pre-migration backups survive rotation.
const retainedBackups = 3

// backupSuffix matches what snapshotBeforeMigration appends to the database
// filename: one of its callers' labels and os.CreateTemp's random number. A
// label missing here is never rotated.
const backupSuffix = `\.backup-(?:v([0-9]+)-to-v[0-9]+|v([0-9]+)-modules|canonical-session-keys|feature-session-keys)-[0-9]+\.db$`

type migrationBackup struct {
	path  string
	info  os.FileInfo
	label int // schema version in the name, 0 when the name has none
}

// RotateBackups deletes this database's automatic pre-migration backups beyond
// the newest three by modification time. It deletes nothing unless every
// backup can be listed and the newest passes an integrity check. An old backup
// that cannot be verified or deleted is kept and reported in the error.
//
// Call it only once every startup migration has succeeded.
func (d *DB) RotateBackups(ctx context.Context) error {
	path, err := databasePath(ctx, d.reader())
	if err != nil || path == "" {
		return err
	}
	backups, err := listBackups(path)
	if err != nil {
		return fmt.Errorf("listing pre-migration backups: %w", err)
	}
	if len(backups) <= retainedBackups {
		return nil
	}
	newest := backups[0]
	newestVersion, err := newest.verify(ctx, true)
	if err != nil {
		return fmt.Errorf("verifying newest pre-migration backup: %w", err)
	}
	var errs []error
	for _, old := range backups[retainedBackups:] {
		version, err := old.verify(ctx, false)
		if ctx.Err() != nil {
			return errors.Join(append(errs, ctx.Err())...)
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if version > newestVersion {
			continue // an older schema was restored; nothing newer replaces this copy
		}
		if err := newest.unchanged(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		if err := os.Remove(old.path); err != nil {
			errs = append(errs, err)
			continue
		}
		log.WithFields(log.Fields{"path": old.path, "bytes": old.info.Size()}).Info("state: removed old pre-migration backup")
	}
	return errors.Join(errs...)
}

// listBackups returns the automatic backups of the database at path, newest
// first. Any failure returns no backups at all.
func listBackups(path string) ([]migrationBackup, error) {
	dir, base := filepath.Split(path)
	pattern := regexp.MustCompile(`^` + regexp.QuoteMeta(base) + backupSuffix)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var backups []migrationBackup
	for _, entry := range entries {
		match := pattern.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		info, err := entry.Info() // lstat: a symlink is not a regular file
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		label := 0
		if digits := match[1] + match[2]; digits != "" { // at most one is set
			if label, err = strconv.Atoi(digits); err != nil {
				return nil, err
			}
		}
		backups = append(backups, migrationBackup{path: filepath.Join(dir, entry.Name()), info: info, label: label})
	}
	slices.SortStableFunc(backups, func(a, b migrationBackup) int { return b.info.ModTime().Compare(a.info.ModTime()) })
	return backups, nil
}

// verify returns the backup's schema version after checking that it is an idle
// ocman database at the version its name claims. It reads through its own
// immutable connection, so it creates no sidecar files.
func (b migrationBackup) verify(ctx context.Context, integrity bool) (int, error) {
	dsn := url.URL{Scheme: "file", Path: b.path, RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return 0, err
	}
	defer db.Close()
	version, err := schemaVersion(ctx, db)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", b.path, err)
	}
	if version == 0 || b.label != 0 && version != b.label {
		return 0, fmt.Errorf("%s: unexpected schema v%d", b.path, version)
	}
	if integrity {
		var status string
		if err := db.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&status); err != nil {
			return 0, fmt.Errorf("%s: quick check: %w", b.path, err)
		}
		if status != "ok" {
			return 0, fmt.Errorf("%s: quick check: %s", b.path, status)
		}
	}
	return version, b.unchanged()
}

// unchanged fails when the file was replaced or modified since it was listed,
// or has SQLite sidecars, which mean something opened it for writing.
func (b migrationBackup) unchanged() error {
	info, err := os.Lstat(b.path)
	if err != nil {
		return err
	}
	if !os.SameFile(info, b.info) || !info.ModTime().Equal(b.info.ModTime()) || info.Size() != b.info.Size() {
		return fmt.Errorf("%s: changed during rotation", b.path)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(b.path + suffix); !os.IsNotExist(err) {
			return fmt.Errorf("%s: %s file present or unreadable", b.path, suffix)
		}
	}
	return nil
}
