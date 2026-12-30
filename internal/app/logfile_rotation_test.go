package app

import (
	"bytes"
	stdlog "log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	log "github.com/sirupsen/logrus"
)

func isolateLogger(t *testing.T) {
	t.Helper()
	logger := log.StandardLogger()
	hooks, out := logger.ReplaceHooks(make(log.LevelHooks)), logger.Out
	t.Cleanup(func() { logger.ReplaceHooks(hooks); logger.SetOutput(out) })
}

// The size used to be checked only at startup, so a long run grew without limit.
func TestLogFileRotatesWhileRunning(t *testing.T) {
	isolateLogger(t)
	path := filepath.Join(t.TempDir(), "ocman.log")
	setupLogFile(path)
	if err := os.Truncate(path, logFileMaxBytes+1); err != nil {
		t.Fatal(err)
	}
	log.Info("after the limit")
	if fi, err := os.Stat(path + ".1"); err != nil || fi.Size() != logFileMaxBytes+1 {
		t.Fatalf("log was not moved aside: %v", err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "after the limit") {
		t.Fatalf("new log = %q", b)
	}
}

// ocman-ctl sends stderr to the default log file on Linux, which wrote every
// line twice.
func TestLogFileThatIsAlsoStderrGetsEachLineOnce(t *testing.T) {
	isolateLogger(t)
	path := filepath.Join(t.TempDir(), "ocman.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = f
	t.Cleanup(func() { os.Stderr = stderr; _ = f.Close() })
	log.SetOutput(f)
	setupLogFile(path)
	log.Info("only once")
	b, _ := os.ReadFile(path)
	if n := bytes.Count(b, []byte("only once")); n != 1 {
		t.Fatalf("line written %d times: %q", n, b)
	}
}

// Two processes that share the path each have their own mutex. The second one
// must not move the new file over the log that the first just set aside.
func TestConcurrentRotationKeepsTheOldLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ocman.log")
	for round := range 200 {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, logFileMaxBytes+1); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var writers sync.WaitGroup
		for range 8 {
			writers.Go(func() {
				<-start
				f, err := openLogFile(path)
				if err != nil {
					t.Error(err)
					return
				}
				_ = f.Close()
			})
		}
		close(start)
		writers.Wait()
		if fi, err := os.Stat(path + ".1"); err != nil || fi.Size() != logFileMaxBytes+1 {
			t.Fatalf("round %d: the old log was lost: %v %v", round, fi, err)
		}
	}
}

// A process can find the log too large and pause. By the time it rotates,
// another process has done so and the path holds the new, small file.
func TestLateRotationLeavesTheNewLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ocman.log")
	for name, text := range map[string]string{path: "new\n", path + ".1": "history\n"} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := rotateLogFile(path); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{path: "new\n", path + ".1": "history\n"} {
		if b, err := os.ReadFile(name); string(b) != want {
			t.Errorf("%s = %q, %v; want %q", filepath.Base(name), b, err, want)
		}
	}
}

func TestLogFileFollowsAnotherProcessRotation(t *testing.T) {
	isolateLogger(t)
	path := filepath.Join(t.TempDir(), "ocman.log")
	setupLogFile(path)
	if err := os.Truncate(path, logFileMaxBytes+1); err != nil {
		t.Fatal(err)
	}
	// The other process moved the file and already wrote to a new one.
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("from the other process\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	log.Info("from this process")
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "from the other process") || !strings.Contains(string(b), "from this process") {
		t.Fatalf("log = %q", b)
	}
	if fi, err := os.Stat(path + ".1"); err != nil || fi.Size() != logFileMaxBytes+1 {
		t.Fatalf("the moved log was replaced: %v", err)
	}
}

func TestParseLogLevel(t *testing.T) {
	for value, want := range map[string]log.Level{"error": log.ErrorLevel, "warn": log.WarnLevel, "info": log.InfoLevel, "debug": log.DebugLevel} {
		if got, err := parseLogLevel(value); err != nil || got != want {
			t.Errorf("parseLogLevel(%q) = %v, %v", value, got, err)
		}
	}
	for _, value := range []string{"", "fatal", "verbose"} {
		if _, err := parseLogLevel(value); err == nil {
			t.Errorf("parseLogLevel(%q) was accepted", value)
		}
	}
}

func TestStandardLoggerReachesTheLogFile(t *testing.T) {
	isolateLogger(t)
	path := filepath.Join(t.TempDir(), "ocman.log")
	setupLogFile(path)
	stdlog.New(stdLogWriter{}, "", 0).Print("http: something odd")
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), `level=error msg="http: something odd" source=stdlog`) {
		t.Fatalf("log = %q", b)
	}
}

// A crash ends the process, so it happens in a child. It must reach the file
// after a rotation too.
func TestCrashReportReachesTheLogFile(t *testing.T) {
	if path := os.Getenv("OCMAN_TEST_CRASH_LOG"); path != "" {
		setupLogFile(path)
		if err := os.Truncate(path, logFileMaxBytes+1); err != nil {
			t.Fatal(err)
		}
		log.Info("rotate")
		done := make(chan struct{})
		go func() { defer close(done); panic("crash for the test") }()
		<-done
		return
	}
	path := filepath.Join(t.TempDir(), "ocman.log")
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashReportReachesTheLogFile$")
	cmd.Env = append(os.Environ(), "OCMAN_TEST_CRASH_LOG="+path)
	if err := cmd.Run(); err == nil {
		t.Fatal("the child did not crash")
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "crash for the test") || !strings.Contains(string(b), "goroutine ") {
		t.Fatalf("log = %q", b)
	}
}
