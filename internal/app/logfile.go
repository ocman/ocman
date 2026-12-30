package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"syscall"

	log "github.com/sirupsen/logrus"
)

// logFileMaxBytes caps the log file: a larger file is moved to <path>.1
// (replacing any previous one) before the next line is written.
const logFileMaxBytes = 10 << 20

// defaultLogPath is ~/Library/Logs/ocman/ocman.log on macOS, otherwise
// $XDG_STATE_HOME/ocman/ocman.log (default ~/.local/state).
func defaultLogPath(goos, home, xdgState string) string {
	if goos == "darwin" {
		return filepath.Join(home, "Library", "Logs", "ocman", "ocman.log")
	}
	if xdgState == "" {
		xdgState = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(xdgState, "ocman", "ocman.log")
}

// resolveLogPath maps the -log-file flag to a path: empty means the default,
// "-" or "off" disables the file (stderr only, returns "").
func resolveLogPath(flagValue, goos, home, xdgState string) string {
	switch flagValue {
	case "-", "off":
		return ""
	case "":
		return defaultLogPath(goos, home, xdgState)
	}
	return flagValue
}

// openLogFile creates the directory (0700) and opens path for appending
// (0600), first moving an oversized file aside to path+".1".
func openLogFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if fi, err := os.Stat(path); err == nil && fi.Size() > logFileMaxBytes {
		if err := rotateLogFile(path); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

// rotateLogFile moves path aside, unless another ocman process sharing it did so
// first. Moving the new file as well would replace the log just set aside. Only
// the process that has the file at path locked may move it.
func rotateLogFile(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // moved, and the new file is not there yet
	}
	if err != nil {
		return err
	}
	defer f.Close() // also releases the lock
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	locked, err := f.Stat()
	if err != nil {
		return err
	}
	if locked.Size() <= logFileMaxBytes {
		return nil // moved before this process opened it: this is the new file
	}
	current, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !os.SameFile(locked, current) {
		return nil // moved while waiting for the lock
	}
	if err != nil {
		return err
	}
	return os.Rename(path, path+".1")
}

// parseLogLevel accepts the levels ocman uses. "panic" and "fatal" would hide
// every error.
func parseLogLevel(value string) (log.Level, error) {
	switch value {
	case "error", "warn", "info", "debug":
		return log.ParseLevel(value)
	}
	return 0, fmt.Errorf("invalid -log-level %q: use error, warn, info or debug", value)
}

// logFile is the open log file. It moves the file aside when it is too large
// and receives the runtime's report when the process crashes.
type logFile struct {
	mu   sync.Mutex
	path string
	file *os.File
}

func newLogFile(path string) (*logFile, error) {
	f, err := openLogFile(path)
	if err != nil {
		return nil, err
	}
	l := &logFile{path: path}
	l.use(f)
	return l, nil
}

// use switches to f. A crash report otherwise goes only to stderr, which a
// desktop app does not have. Without it logging still works.
func (l *logFile) use(f *os.File) {
	l.file = f
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
}

func (l *logFile) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if fi, err := l.file.Stat(); err == nil && fi.Size() > logFileMaxBytes {
		// Another ocman process may share the path and have moved the file
		// already; opening the path again is then enough. On failure keep the
		// current file: a large log is better than none.
		if f, err := openLogFile(l.path); err == nil {
			old := l.file
			l.use(f)
			_ = old.Close()
		}
	}
	return l.file.Write(b)
}

// isStderr reports whether stderr is redirected to the log file.
func (l *logFile) isStderr() bool {
	file, err := l.file.Stat()
	if err != nil {
		return false
	}
	stderr, err := os.Stderr.Stat()
	return err == nil && os.SameFile(file, stderr)
}

// stdLogWriter sends Go's standard logger to logrus, so what net/http and other
// libraries report reaches the log file too. Its lines have no level. They are
// logged as errors, because net/http reports a handler's panic this way and that
// must survive every -log-level.
type stdLogWriter struct{}

func (stdLogWriter) Write(b []byte) (int, error) {
	log.WithField("source", "stdlog").Error(string(bytes.TrimSpace(b)))
	return len(b), nil
}

// fileHook writes every entry to a file with a plain (uncolored) formatter,
// while the logger's own output stays colored stderr.
type fileHook struct {
	file      io.Writer
	formatter log.Formatter
}

func (h *fileHook) Levels() []log.Level { return log.AllLevels }

func (h *fileHook) Fire(e *log.Entry) error {
	b, err := h.formatter.Format(e)
	if err != nil {
		return err
	}
	_, err = h.file.Write(b)
	return err
}

// setupLogFile adds the log file to the standard logger and returns its
// path ("" when disabled or unavailable). Failure warns and continues.
func setupLogFile(path string) string {
	if path == "" {
		return ""
	}
	f, err := newLogFile(path)
	if err != nil {
		log.WithError(err).WithField("path", path).Warn("cannot open log file; logging to stderr only")
		return ""
	}
	if f.isStderr() {
		// ocman-ctl appends stderr to the same file: write each line once.
		log.SetOutput(io.Discard)
	}
	log.AddHook(&fileHook{file: f, formatter: &log.TextFormatter{DisableColors: true, FullTimestamp: true}})
	return path
}
