package antigravityhistory

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"

	"github.com/ocman/ocman/internal/db"
	_ "modernc.org/sqlite"
)

const summaryPath = "conversation_summaries.db"

// SQLite opens its own path and sidecars, so passing it the native path would
// bypass os.Root. Copy only confined regular files into a private directory,
// and reject the copy if any file changed while it was being taken. Include
// the WAL for committed pages SQLite has not yet written to the main file.
// SQLite can rebuild its shared-memory index in the private directory.
func openSummary(ctx context.Context, root *os.Root) (*sql.DB, func(), error) {
	// Fail closed during rollback-journal writes. A rollback journal can also
	// name a super-journal outside the copy, so never pass it to SQLite.
	if err := checkRollbackJournal(root); err != nil {
		return nil, nil, err
	}
	paths := [...]string{summaryPath, summaryPath + "-wal"}
	var files [len(paths)]*os.File
	var before [len(paths)]fingerprint
	for n, path := range paths {
		file, fp, err := openRegular(root, path)
		if n != 0 && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		defer file.Close()
		files[n], before[n] = file, fp
	}
	if err := checkRollbackJournal(root); err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "ocman-antigravity-index-")
	if err != nil {
		return nil, nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()
	for n, file := range files {
		if file == nil {
			continue
		}
		if err := copySummaryFile(ctx, filepath.Join(dir, paths[n]), file, before[n].size); err != nil {
			return nil, nil, err
		}
	}
	for n, path := range paths {
		after, err := fileFingerprint(root, path)
		if err != nil || after != before[n] {
			return nil, nil, db.ErrHistoryChanged
		}
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(dir, summaryPath), RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=trusted_schema(0)"}
	conn, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, nil, err
	}
	keep = true
	return conn, func() {
		_ = conn.Close()
		_ = os.RemoveAll(dir)
	}, nil
}

func checkRollbackJournal(root *os.Root) error {
	_, err := root.Lstat(summaryPath + "-journal")
	if err == nil {
		return db.ErrHistoryChanged
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func copySummaryFile(ctx context.Context, path string, source *os.File, size int64) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(file, contextReader{ctx, source}, size)
	closeErr := file.Close()
	if errors.Is(err, io.EOF) {
		return db.ErrHistoryChanged
	}
	return errors.Join(err, closeErr)
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
