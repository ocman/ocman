package antigravity

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/conversationingest"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/testutil"
)

// agy alternates between two timestamps for an untouched conversation, both in
// its ACP session list and in its native summary index.
func TestUnstableACPTimestampsDoNotReimportUnchangedHistory(t *testing.T) {
	root := testutil.ShortTempDir(t, "agflip-")
	storage, err := state.Open(filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	standalone := filepath.Join(root, "store")
	seedStandaloneWithParent(t, standalone, standaloneID, "")
	transcript := filepath.Join(standalone, "brain", standaloneID, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	appendFile(t, transcript, `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-08T15:43:23Z","content":"hello from acp"}`+"\n")
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\necho 1.5.25\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	control := filepath.Join(root, "control")
	if err := os.MkdirAll(control, 0o700); err != nil {
		t.Fatal(err)
	}
	prev := newACPHistoryReader
	newACPHistoryReader = fakeACPReaderFactory(t, "flip:"+control, nil)
	t.Cleanup(func() { newACPHistoryReader = prev })
	p, err := NewManaged(t.Context(), Config{Root: standalone, DataDir: root, State: storage, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)

	store, err := statev2.Open(filepath.Join(root, "statev2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m := conversationingest.NewModule(conversationingest.Deps{
		Store: store, OwnerID: "owner", PollInterval: 10 * time.Millisecond, Debounce: time.Millisecond,
		ReadTimeout: 10 * time.Second, VerifyInterval: time.Hour,
		Sources: []conversationingest.Source{{AdapterID: ID, Reader: p}},
	})
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })

	calls := func(name string) int {
		data, err := os.ReadFile(filepath.Join(control, name))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return len(data)
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	session := func() statev2.Session {
		t.Helper()
		instances, err := store.Instances(t.Context(), "owner", ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, instance := range instances {
			sessions, err := store.Sessions(t.Context(), instance.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range sessions {
				if s.SessionID == standaloneID {
					return s
				}
			}
		}
		return statev2.Session{}
	}
	native, err := sql.Open("sqlite", filepath.Join(standalone, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = native.Close() })
	settled := func(after string) {
		t.Helper()
		revision, loads := session().Revision, calls("loads")
		for _, stamp := range []string{"2026-12-08 15:43:26+00:00", "2026-12-08 15:43:30+00:00"} {
			if _, err := native.Exec(`UPDATE conversation_summaries SET last_modified_time = ?`, stamp); err != nil {
				t.Fatal(err)
			}
			lists := calls("lists")
			waitFor("more polls", func() bool { return calls("lists") >= lists+4 })
		}
		if got := session().Revision; got != revision || calls("loads") != loads {
			t.Fatalf("after %s: revision %d -> %d, loads %d -> %d without a content change", after, revision, got, loads, calls("loads"))
		}
	}

	// The poll after an import must have started before the state is compared.
	next := func(what string, ok func() bool) {
		t.Helper()
		waitFor(what, ok)
		lists := calls("lists")
		waitFor("the next poll", func() bool { return calls("lists") >= lists+2 })
		settled(what)
	}
	next("the first import", func() bool { return session().Revision > 0 })
	first := session().Revision

	appendFile(t, filepath.Join(control, "message"), "a new message")
	appendFile(t, transcript, `{"step_index":1,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-08T15:44:00Z","content":"a new message"}`+"\n")
	next("the new message", func() bool { return session().Revision > first })
	stored, err := store.RecentUserMessages(t.Context(), "owner", ID, standaloneID, 10)
	if err != nil || !slices.Contains(stored, "a new message") {
		t.Fatalf("stored user messages = %q, %v", stored, err)
	}
	second := session().Revision

	appendFile(t, filepath.Join(control, "title"), "Renamed")
	next("the new title", func() bool { return session().Title == "Renamed" })
	if session().Revision <= second {
		t.Fatal("title change did not commit a revision")
	}

	entries, err := p.HistoryInventory(t.Context())
	if err != nil || len(entries) != 1 {
		t.Fatalf("inventory = %+v, %v", entries, err)
	}
	snap, err := p.HistorySnapshot(t.Context(), standaloneID)
	if err != nil || snap.Version != entries[0].Version || !bytes.HasPrefix([]byte(snap.Version), []byte("acp:")) {
		t.Fatalf("snapshot = %+v, %v; inventory version %q", snap, err, entries[0].Version)
	}
	if last := snap.Messages[len(snap.Messages)-1]; !bytes.Contains(snap.Parts[len(snap.Parts)-1].Data, []byte("a new message")) || last.TimeCreated > snap.Session.TimeUpdated {
		t.Fatalf("last message = %+v, updated %d", last, snap.Session.TimeUpdated)
	}
}

// The version no longer moves with the summary index, so a snapshot that could
// not read the index must be retried, and its dates must not leak into it.
func TestACPSnapshotNativeMetadataIsRetriedAndStable(t *testing.T) {
	root := testutil.ShortTempDir(t, "agmeta-")
	seedStandaloneWithParent(t, root, standaloneID, "parent-conv-1")
	transcript := filepath.Join(root, "brain", standaloneID, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o700); err != nil {
		t.Fatal(err)
	}
	appendFile(t, transcript, `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-08T15:43:23Z","content":"hello"}`+"\n")
	p, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	p.acpExternal = fakeACPReaderFactory(t, "ok", nil)("", root, "test", nil)
	t.Cleanup(func() { _ = p.acpExternal.Close() })

	journal := filepath.Join(root, "conversation_summaries.db-journal")
	appendFile(t, journal, "busy")
	if snap, err := p.HistorySnapshot(t.Context(), standaloneID); !errors.Is(err, db.ErrHistoryChanged) {
		t.Fatalf("snapshot while the index is being written = %+v, %v; want ErrHistoryChanged", snap, err)
	}
	if err := os.Remove(journal); err != nil {
		t.Fatal(err)
	}
	native, err := sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = native.Close() })
	want := time.Date(2026, 12, 8, 15, 43, 23, 0, time.UTC).UnixMilli()
	for _, stamp := range []string{"2026-12-08 15:43:10+00:00", "2026-12-08 15:43:14+00:00"} {
		if _, err := native.Exec(`UPDATE conversation_summaries SET last_modified_time = ?, last_user_input_time = ?`, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		snap, err := p.HistorySnapshot(t.Context(), standaloneID)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Session.ParentID != "parent-conv-1" || snap.Session.TimeCreated != want {
			t.Errorf("index date %s: parent %q, created %d; want parent-conv-1, %d", stamp, snap.Session.ParentID, snap.Session.TimeCreated, want)
		}
	}

	// A conversation the index does not list yet still imports.
	if _, err := native.Exec(`DELETE FROM conversation_summaries`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.HistorySnapshot(t.Context(), standaloneID); err != nil {
		t.Fatalf("snapshot without an index row: %v", err)
	}
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
