package acpexec

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

// captureLogs records logrus entries at every level and fails the test if
// anything bypasses logrus through slog's default logger.
func captureLogs(t *testing.T) *logtest.Hook {
	t.Helper()
	oldLevel, oldOutput := log.GetLevel(), log.StandardLogger().Out
	oldHooks := log.StandardLogger().ReplaceHooks(log.LevelHooks{})
	log.SetLevel(log.DebugLevel)
	log.SetOutput(io.Discard)
	hook := logtest.NewLocal(log.StandardLogger())
	var leaked bytes.Buffer
	oldSlog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&leaked, nil)))
	t.Cleanup(func() {
		slog.SetDefault(oldSlog)
		log.StandardLogger().ReplaceHooks(oldHooks)
		log.SetLevel(oldLevel)
		log.SetOutput(oldOutput)
		if leaked.Len() > 0 {
			t.Errorf("SDK diagnostics bypassed logrus: %s", leaked.String())
		}
	})
	return hook
}

// waitForLog polls because the SDK logs after it signals Done.
func waitForLog(t *testing.T, hook *logtest.Hook, message string) *log.Entry {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		for _, entry := range hook.AllEntries() {
			if entry.Message == message {
				return entry
			}
		}
	}
	t.Fatalf("no %q log entry", message)
	return nil
}

func TestOwnCloseLogsAtDebug(t *testing.T) {
	hook := captureLogs(t)
	c := startTestClient(t, "normal", Handlers{})
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	entry := waitForLog(t, hook, "ACP: connection closed")
	if entry.Level != log.DebugLevel {
		t.Errorf("level = %v, want debug for a connection ocman closed", entry.Level)
	}
	if entry.Data["command"] == "" || entry.Data["command"] == nil {
		t.Errorf("entry does not name the agent command: %v", entry.Data)
	}
}

func TestPeerDisconnectLogsAtInfo(t *testing.T) {
	hook := captureLogs(t)
	output, peer := io.Pipe()
	newWire(callbacks{}, io.Discard, output, sdkLogger("agent", func() bool { return false }))
	_ = peer.Close()
	if entry := waitForLog(t, hook, "ACP: connection closed"); entry.Level != log.InfoLevel {
		t.Errorf("level = %v, want info for an unexpected disconnect", entry.Level)
	}
}

func TestMalformedMessageLogOmitsContent(t *testing.T) {
	hook := captureLogs(t)
	output, peer := io.Pipe()
	newWire(callbacks{}, io.Discard, output, sdkLogger("agent", func() bool { return false }))
	const line = `{"private prompt`
	if _, err := io.WriteString(peer, line+"\n"); err != nil {
		t.Fatal(err)
	}
	entry := waitForLog(t, hook, "ACP: failed to parse incoming message")
	_ = peer.Close()
	waitForLog(t, hook, "ACP: connection closed")
	if _, ok := entry.Data["raw"]; ok || entry.Data["raw_bytes"] != len(line) {
		t.Errorf("fields = %v, want only the size of the raw message", entry.Data)
	}
	if entry.Level != log.ErrorLevel || entry.Data[log.ErrorKey] == nil {
		t.Errorf("level = %v, fields = %v; want an error entry with its cause", entry.Level, entry.Data)
	}
}

func TestSDKLoggerKeepsAttributes(t *testing.T) {
	hook := captureLogs(t)
	sdkLogger("agent", func() bool { return false }).With("a", 1).WithGroup("g").Warn("m", "b", 2)
	entry := waitForLog(t, hook, "ACP: m")
	if entry.Level != log.WarnLevel || entry.Data["a"] != int64(1) || entry.Data["b"] != int64(2) {
		t.Errorf("level = %v, fields = %v", entry.Level, entry.Data)
	}
}

// The SDK logs a disconnect after signaling Done, so a caller reacting to Done
// can close the client before the log entry is written.
func TestCleanupAfterPeerDisconnectLogsAtInfo(t *testing.T) {
	hook := captureLogs(t)
	stdout, peer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, stdin := io.Pipe()
	p := &process{stdin: stdin, stdout: stdout}
	_ = peer.Close()
	if _, err := p.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("read error = %v, want EOF", err)
	}
	p.disconnect()
	sdkLogger("agent", p.endedByOcman).Info("connection closed")
	if entry := waitForLog(t, hook, "ACP: connection closed"); entry.Level != log.InfoLevel {
		t.Errorf("level = %v, want info when the agent disconnected first", entry.Level)
	}
}
