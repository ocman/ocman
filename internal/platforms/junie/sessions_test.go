package junie

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func TestImportsHistoryWithTheTimesOfItsPrompts(t *testing.T) {
	cfg := testConfig(t)
	addSession(t, cfg.Root, managedID, "/work")
	addTurn(cfg.Root, managedID, "two")
	// Junie sends its state after the history, which is not part of it.
	if err := os.WriteFile(filepath.Join(cfg.Root, "failed"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p := fakeJunie(t, cfg)
	entries, err := p.HistoryInventory(t.Context())
	if err != nil || len(entries) != 1 {
		t.Fatalf("inventory = %+v, %v", entries, err)
	}
	for range 2 { // the late state of one read must not reach the next
		snapshot, err := p.HistorySnapshot(t.Context(), managedID)
		if err != nil {
			t.Fatal(err)
		}
		first := time.Date(2026, 12, 31, 12, 35, 0, 0, time.Local).UnixMilli()
		var got []int64
		for _, m := range snapshot.Messages {
			got = append(got, m.TimeCreated)
		}
		if len(got) != 4 || got[0] != first || got[1] != first+1 || got[2] != first+1000 || got[3] != first+1001 {
			t.Fatalf("times = %v, want them from %d", got, first)
		}
		if s := snapshot.Session; s.Title != "Started in the CLI" || s.Directory != "/work" || s.Platform != ID || s.TimeCreated != first {
			t.Fatalf("session = %+v", s)
		}
	}
	// Reading runs nothing of the project, and leaves no session open.
	if got := lines(t, cfg.Root, "args"); len(got) != 1 || got[0] != "--acp=true --skip-update-check" {
		t.Fatalf("started with %q", got)
	}
	if open, err := os.ReadDir(filepath.Join(cfg.Root, "processes")); err != nil || len(open) != 0 {
		t.Fatalf("still open: %v, %v", open, err)
	}
}

func TestOriginReadsThePromptTime(t *testing.T) {
	at := time.Date(2026, 12, 31, 12, 35, 24, 0, time.Local).UnixMilli()
	for id, want := range map[string]int64{
		"prompt-261231-123524-x564": at, "msg-261231-123524-ab": at,
		"": 0, "prompt": 0, "prompt-261231": 0, "prompt-261331-123524-x": 0, "other-261231-123524-x": 0, "prompt-x-y-z": 0,
	} {
		p := acp.SessionNotification{Update: acp.SessionUpdate{UserMessageChunk: &acp.SessionUpdateUserMessageChunk{MessageId: (*acp.MessageId)(&id)}}}
		if _, got := origin(p); got != want {
			t.Errorf("origin(%q) = %d, want %d", id, got, want)
		}
	}
	if _, got := origin(acp.SessionNotification{}); got != 0 {
		t.Errorf("time of an answer = %d", got)
	}
}

// Loading a missing session would create an empty one in the user's home.
func TestADeletedSessionIsNotLoaded(t *testing.T) {
	cfg := testConfig(t)
	addSession(t, cfg.Root, managedID, "/work")
	p := fakeJunie(t, cfg)
	if _, err := p.HistoryInventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cfg.Root, "sessions", managedID)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := p.HistorySnapshot(t.Context(), managedID); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("deleted session = %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the session came back: %v", err)
	}
	if err := checkExists(cfg.Root, "../sessions"); !notFound(err) {
		t.Fatalf("a path as ID = %v", err)
	}
}

func TestASessionIsOpenOnlyWhileItsProcessLives(t *testing.T) {
	home, now := testConfig(t).Root, time.Now()
	addSession(t, home, managedID, "/work")
	check := func(name string, want bool) {
		t.Helper()
		if err := checkOpen(home, managedID); openElsewhere(err) != want || err != nil && !want {
			t.Errorf("%s: %v, want open = %v", name, err, want)
		}
	}
	check("no registry", false)
	path := holdSession(t, home, managedID, os.Getpid(), now)
	check("open", true)
	if err := os.Rename(path, filepath.Join(filepath.Dir(path), "renamed-"+managedID)); err != nil {
		t.Fatal(err)
	}
	check("renamed entry", true)

	reset := func() {
		t.Helper()
		if err := os.RemoveAll(filepath.Dir(path)); err != nil {
			t.Fatal(err)
		}
	}
	reset()
	// The process ID now belongs to a program that started after the entry.
	holdSession(t, home, managedID, os.Getpid(), now.Add(-24*365*time.Hour))
	check("reused process ID", false)

	reset()
	ended := exec.Command("true")
	if err := ended.Run(); err != nil {
		t.Fatal(err)
	}
	holdSession(t, home, managedID, ended.Process.Pid, now)
	check("ended process", false)

	reset()
	holdSession(t, home, managedID+"-other", os.Getpid(), now)
	check("another session", false)
	for _, broken := range []string{"", "{", `{"sessionId":"` + managedID + `"}`} {
		if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
			t.Fatal(err)
		}
		check("entry "+broken, false)
	}
}

// The user can keep a session open in the CLI for days, so ocman reads it. A
// session ocman runs waits, because its turn can be half done.
func TestOnlySessionsRunByOcmanWaitWhileOpen(t *testing.T) {
	cfg := testConfig(t)
	addSession(t, cfg.Root, managedID, "/work")
	p := fakeJunie(t, cfg)
	entry := holdSession(t, cfg.Root, managedID, os.Getpid(), time.Now())
	read := func() error { _, err := p.HistorySnapshot(t.Context(), managedID); return err }
	if err := read(); err != nil {
		t.Fatalf("CLI session = %v", err)
	}
	bindSession(t, p, `{"directory":"/work","created":7}`)
	if err := read(); !errors.Is(err, db.ErrHistoryChanged) {
		t.Fatalf("managed session = %v, want a deferred read", err)
	}
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if err := read(); err != nil {
		t.Fatalf("closed session = %v", err)
	}
	bindSession(t, p, `{`)
	if err := read(); err == nil {
		t.Fatal("read a session with a broken record")
	}
}

func TestHistoryEndsWhenJunieSendsItsState(t *testing.T) {
	for update, want := range map[string]bool{
		`{"sessionUpdate":"available_commands_update","availableCommands":[]}`:              true,
		`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"answer"}}`: false,
	} {
		var u acp.SessionUpdate
		if err := json.Unmarshal([]byte(update), &u); err != nil {
			t.Fatal(err)
		}
		if got := historyEnd(acp.SessionNotification{Update: u}); got != want {
			t.Errorf("%s = %v", update, got)
		}
	}
}
