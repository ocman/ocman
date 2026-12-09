package antigravityhistory

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sync"

	"github.com/ocman/ocman/internal/db"
	_ "modernc.org/sqlite"
)

const summaryPath = "conversation_summaries.db"

// summaryCache keeps one private copy of the summary index per store, so
// backfilling N conversations does not copy the index N times. A copy is
// reused only while the source files still have the fingerprints it was taken
// at; readers hold a reference, and a replaced copy is removed after its last
// reader releases it.
type summaryCache struct {
	mu      sync.Mutex
	current *summaryView
	closed  bool
}

type summaryView struct {
	key  summaryKey
	dir  string
	conn *sql.DB
	refs int
	// stale views are removed once refs reaches zero.
	stale bool
}

// summaryKey identifies the summary index content. File timestamps can be
// coarser than successive writes, so it also includes the SQLite header,
// whose change counter moves on every rollback-journal commit, and the WAL
// header, whose salts change whenever the WAL restarts. Appended WAL commits
// change its size.
type summaryKey struct {
	files     [2]fingerprint
	dbHeader  [100]byte
	walHeader [32]byte
}

var summaryPaths = [...]string{summaryPath, summaryPath + "-wal"}

// Close removes the private summary copy. Later reads still work but no
// longer keep a copy between calls.
func (i *Index) Close() error {
	c := &i.summary
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.retire(c.current)
	c.current = nil
	return nil
}

func (i *Index) openSummary(ctx context.Context, root *os.Root) (*sql.DB, func(), error) {
	c := &i.summary
	c.mu.Lock()
	defer c.mu.Unlock()
	if view := c.current; view != nil {
		key, err := summaryFingerprints(root)
		if err == nil && key == view.key {
			return view.conn, c.acquire(view), nil
		}
		c.retire(view)
		c.current = nil
	}
	view, err := copySummary(ctx, root)
	if err != nil {
		return nil, nil, err
	}
	if c.closed {
		view.stale = true
	} else {
		c.current = view
	}
	return view.conn, c.acquire(view), nil
}

func (c *summaryCache) acquire(view *summaryView) func() {
	view.refs++
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			view.refs--
			if view.stale && view.refs == 0 {
				view.remove()
			}
		})
	}
}

func (c *summaryCache) retire(view *summaryView) {
	if view == nil {
		return
	}
	view.stale = true
	if view.refs == 0 {
		view.remove()
	}
}

func (v *summaryView) remove() {
	_ = v.conn.Close()
	_ = os.RemoveAll(v.dir)
}

// summaryFingerprints validates a cached copy with the same checks a new copy
// passes: no rollback journal, and unchanged index and WAL files.
func summaryFingerprints(root *os.Root) (summaryKey, error) {
	var key summaryKey
	if err := checkRollbackJournal(root); err != nil {
		return key, err
	}
	for n, path := range summaryPaths {
		file, fp, err := openRegular(root, path)
		if n != 0 && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return key, err
		}
		key.files[n] = fp
		err = readHeader(file, n, &key)
		_ = file.Close()
		if err != nil {
			return key, err
		}
	}
	return key, checkRollbackJournal(root)
}

func readHeader(file *os.File, n int, key *summaryKey) error {
	header := key.dbHeader[:]
	if n != 0 {
		header = key.walHeader[:]
	}
	_, err := file.ReadAt(header, 0)
	if errors.Is(err, io.EOF) {
		// A short or empty file has no complete header; its size is keyed.
		return nil
	}
	return err
}

// SQLite opens its own path and sidecars, so passing it the native path would
// bypass os.Root. Copy only confined regular files into a private directory,
// and reject the copy if any file changed while it was being taken. Include
// the WAL for committed pages SQLite has not yet written to the main file.
// SQLite can rebuild its shared-memory index in the private directory.
func copySummary(ctx context.Context, root *os.Root) (*summaryView, error) {
	// Fail closed during rollback-journal writes. A rollback journal can also
	// name a super-journal outside the copy, so never pass it to SQLite.
	if err := checkRollbackJournal(root); err != nil {
		return nil, err
	}
	var files [len(summaryPaths)]*os.File
	before, err := summaryFingerprints(root)
	if err != nil {
		return nil, err
	}
	for n, path := range summaryPaths {
		file, fp, err := openRegular(root, path)
		if n != 0 && errors.Is(err, os.ErrNotExist) {
			if before.files[n] == (fingerprint{}) {
				continue
			}
			return nil, db.ErrHistoryChanged
		}
		if err != nil {
			return nil, err
		}
		defer file.Close()
		if fp != before.files[n] {
			return nil, db.ErrHistoryChanged
		}
		files[n] = file
	}
	if err := checkRollbackJournal(root); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "ocman-antigravity-index-")
	if err != nil {
		return nil, err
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
		if err := copySummaryFile(ctx, filepath.Join(dir, summaryPaths[n]), file, before.files[n].size); err != nil {
			return nil, err
		}
	}
	if after, err := summaryFingerprints(root); err != nil || after != before {
		return nil, db.ErrHistoryChanged
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(dir, summaryPath), RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=trusted_schema(0)&_pragma=busy_timeout(10000)"}
	conn, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	keep = true
	return &summaryView{key: before, dir: dir, conn: conn}, nil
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
