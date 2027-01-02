package sqliteutil

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	log "github.com/sirupsen/logrus"
)

// cloneAttempts bounds how often a clone restarts because another process
// committed between the checkpoint and the write lock.
const cloneAttempts = 3

// cloneBusyTimeout is how many milliseconds each step of a clone waits for
// other connections. It is short because a full copy can start right away.
const cloneBusyTimeout = 250

// cloneFile replaces the reserved owner-only file dst with a copy-on-write
// clone of src, or fails and leaves dst empty. It must never close a
// descriptor of src: that would drop the POSIX locks SQLite holds on it. It is
// a variable so tests can simulate other filesystems and interrupted copies.
var cloneFile = cloneFileOS

// afterCheckpoint lets tests commit between the checkpoint and the write lock.
var afterCheckpoint = func() {}

// Snapshot reserves an owner-only temporary file in dir matching tempPattern,
// writes a consistent SQLite snapshot using copyDB (defaulting to
// CopyDatabase), syncs the file, publishes it via publish, and syncs dir. On
// any error before publish succeeds, the temp file is removed.
func Snapshot(db *sql.DB, dir, tempPattern string, copyDB func(*sql.DB, string) error, publish func(tmp string) error) error {
	file, err := os.CreateTemp(dir, tempPattern)
	if err != nil {
		return fmt.Errorf("reserving snapshot: %w", err)
	}
	tmp := file.Name()
	published := false
	defer func() {
		if !published {
			_ = os.Remove(tmp)
		}
	}()
	if err := file.Close(); err != nil {
		return fmt.Errorf("reserving snapshot: %w", err)
	}
	if copyDB == nil {
		copyDB = CopyDatabase
	}
	if err := copyDB(db, tmp); err != nil {
		return fmt.Errorf("snapshotting database: %w", err)
	}
	// A clone may have replaced the reserved file, so sync what is there now.
	if err := syncFile(tmp); err != nil {
		return fmt.Errorf("syncing snapshot: %w", err)
	}
	if err := publish(tmp); err != nil {
		return fmt.Errorf("publishing snapshot: %w", err)
	}
	published = true
	return SyncDir(dir)
}

func syncFile(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return errors.Join(file.Sync(), file.Close())
}

// CopyDatabase writes every committed transaction of db into the empty,
// reserved file dest. It clones the database file when the filesystem can and
// the clone is provably consistent, and runs VACUUM INTO in every other case.
func CopyDatabase(db *sql.DB, dest string) error {
	cloneErr := cloneDatabase(context.Background(), db, dest)
	if cloneErr == nil {
		return nil
	}
	log.WithError(cloneErr).WithField("path", dest).Info("sqlite: cannot clone database; writing a full copy")
	// VACUUM INTO accepts only an empty target.
	if err := discardClone(dest); err != nil {
		return err
	}
	_, err := db.Exec(`VACUUM main INTO ?`, dest)
	return err
}

// discardClone empties the reserved file, keeping its permissions, and removes
// the sidecars SQLite may have left while the clone was checked.
func discardClone(dest string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.Remove(dest + suffix); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.Truncate(dest, 0)
}

// databaseIdentity is what a clone must share with its source.
type databaseIdentity struct {
	pages, pageSize, schema, user, application int64
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func readIdentity(ctx context.Context, q queryer) (databaseIdentity, error) {
	var id databaseIdentity
	err := q.QueryRowContext(ctx, `SELECT page_count, page_size, schema_version, user_version, application_id
		FROM pragma_page_count(), pragma_page_size(), pragma_schema_version(), pragma_user_version(), pragma_application_id()`).
		Scan(&id.pages, &id.pageSize, &id.schema, &id.user, &id.application)
	return id, err
}

// cloneDatabase clones the main database file while it is known to hold every
// committed transaction and no process can change it. See cloneLocked.
func cloneDatabase(ctx context.Context, db *sql.DB, dest string) (err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var timeout int
	if err := conn.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&timeout); err != nil {
		return err
	}
	if timeout > cloneBusyTimeout {
		defer func() {
			if restoreErr := setBusyTimeout(ctx, conn, timeout); restoreErr != nil {
				// The pool must not reuse a connection with the short timeout.
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
				err = errors.Join(err, restoreErr)
			}
		}()
		if err := setBusyTimeout(ctx, conn, cloneBusyTimeout); err != nil {
			return err
		}
	}
	var src string
	if err := conn.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&src); err != nil {
		return err
	}
	if src == "" {
		return errors.New("database has no file")
	}
	var id databaseIdentity
	for attempt := 1; ; attempt++ {
		// Moves every WAL frame into the main file, syncs it and empties the
		// WAL. It reports busy, rather than an error, when another connection
		// still needs the WAL.
		var busy, logFrames, checkpointed int
		if err := conn.QueryRowContext(ctx, `PRAGMA main.wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
			return fmt.Errorf("checkpointing: %w", err)
		}
		if busy != 0 {
			return errors.New("another connection blocks the checkpoint")
		}
		afterCheckpoint()
		id, err = cloneLocked(ctx, conn, src, dest)
		if err == nil {
			break
		}
		if !errors.Is(err, errWALNotEmpty) || attempt == cloneAttempts {
			return err
		}
	}
	return finishClone(ctx, dest, id)
}

func setBusyTimeout(ctx context.Context, conn *sql.Conn, ms int) error {
	_, err := conn.ExecContext(ctx, fmt.Sprintf(`PRAGMA busy_timeout=%d`, ms))
	return err
}

var errWALNotEmpty = errors.New("another connection wrote after the checkpoint")

// cloneLocked holds SQLite's write lock, which excludes writers in every
// process, and then requires an empty WAL. Together these mean the main file
// is complete and stays unchanged: frames can only be appended under that
// lock, and a checkpoint without frames has nothing to write. In rollback
// journal mode there is no WAL and the same lock protects the main file.
func cloneLocked(ctx context.Context, conn *sql.Conn, src, dest string) (id databaseIdentity, err error) {
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return id, fmt.Errorf("locking out writers: %w", err)
	}
	defer func() {
		if _, rollbackErr := conn.ExecContext(ctx, `ROLLBACK`); rollbackErr != nil {
			// Closing the connection is the only other way to release the lock.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			err = errors.Join(err, rollbackErr)
		}
	}()
	if wal, err := os.Stat(src + "-wal"); err == nil && wal.Size() != 0 {
		return id, errWALNotEmpty
	} else if err != nil && !os.IsNotExist(err) {
		return id, err
	}
	if id, err = readIdentity(ctx, conn); err != nil {
		return id, err
	}
	if err := cloneFile(src, dest); err != nil {
		return id, fmt.Errorf("cloning file: %w", err)
	}
	before, err := os.Stat(src)
	if err != nil {
		return id, err
	}
	after, err := os.Stat(dest)
	if err != nil {
		return id, err
	}
	if before.Size() != after.Size() {
		return id, fmt.Errorf("clone has %d of %d bytes", after.Size(), before.Size())
	}
	return id, nil
}

// finishClone opens the clone, checks that it is the same database, and turns
// off WAL mode so that, like a VACUUM INTO copy, it is a single file that
// readers can open without creating sidecars.
func finishClone(ctx context.Context, dest string, want databaseIdentity) error {
	abs, err := filepath.Abs(dest)
	if err != nil {
		return err
	}
	dsn := url.URL{Scheme: "file", Path: abs}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var mode string
	if err := db.QueryRowContext(ctx, `PRAGMA journal_mode=DELETE`).Scan(&mode); err != nil {
		return fmt.Errorf("opening clone: %w", err)
	}
	if mode != "delete" {
		return fmt.Errorf("clone stayed in %s mode", mode)
	}
	got, err := readIdentity(ctx, db)
	if err != nil {
		return fmt.Errorf("reading clone: %w", err)
	}
	if got != want {
		return fmt.Errorf("clone differs from its source: %+v, want %+v", got, want)
	}
	return db.Close()
}
