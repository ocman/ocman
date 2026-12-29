package conversationingest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/historyjournal"
	"github.com/ocman/ocman/internal/statev2"
)

// journalSource is a polled source whose hooks write a history journal.
type journalSource struct {
	*fakeHistory
	dir string
}

func (j *journalSource) HistoryJournalDir() string { return j.dir }

func journalModule(t *testing.T, poll time.Duration) (*Module, *journalSource, *statev2.DB) {
	t.Helper()
	store, err := statev2.Open(t.TempDir() + "/statev2.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	src := &journalSource{fakeHistory: fakeSource("claude"), dir: t.TempDir()}
	m := NewModule(Deps{Store: store, OwnerID: "owner", PollInterval: poll, Debounce: time.Millisecond, ReadTimeout: time.Second,
		VerifyInterval: time.Nanosecond, Sources: []Source{{AdapterID: "claude", Reader: src}}})
	return m, src, store
}

func runModule(t *testing.T, m *Module) func() {
	t.Helper()
	var done sync.WaitGroup
	ctx, cancel := context.WithCancel(t.Context())
	done.Go(func() { m.Run(ctx) })
	return func() { cancel(); done.Wait() }
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

func TestJournalModeRefreshesOnHookRecordsWithoutPolling(t *testing.T) {
	m, src, store := journalModule(t, 20*time.Millisecond)
	stop := runModule(t, m)
	defer stop()
	eventually(t, "startup import did not finish", func() bool { _, ready := m.ReadyInstances(); return ready })
	key := sourceKey("claude")
	if text, _ := importText(t, store, key); text != "claude" {
		t.Fatalf("startup import = %q", text)
	}
	// Many poll intervals pass: neither inventory-wide verification nor
	// periodic rereads run while nothing is journaled.
	src.mu.Lock()
	reads := src.reads
	src.mu.Unlock()
	time.Sleep(120 * time.Millisecond)
	src.mu.Lock()
	idle := src.reads
	src.mu.Unlock()
	if idle != reads {
		t.Fatalf("journal source polled %d snapshots while idle", idle-reads)
	}
	// A transcript changes without a new version hint; the hook record alone
	// makes ingestion reread exactly that session.
	src.mu.Lock()
	src.snapshots["session"] = historySnapshot("from a terminal session")
	src.mu.Unlock()
	if err := historyjournal.Append(src.dir, "claudecode-20261020.jsonl", historyjournal.Record{Session: "session", Type: "Stop"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "hook record was not applied", func() bool {
		detail, err := store.ReadConversation(t.Context(), key, 10, 0)
		return err == nil && len(detail.Parts) == 1 && detail.Parts[0].Text == "from a terminal session"
	})
	eventually(t, "journal offset did not advance", func() bool {
		cursor, _ := store.Checkpoint(t.Context(), key.InstanceID, journalStream("claudecode-20261020.jsonl"))
		return cursor != ""
	})
	eventually(t, "journal source did not stay ready", func() bool { _, ready := m.ReadyInstances(); return ready })
}

func TestJournalModeCatchesUpChangesMadeWhileStopped(t *testing.T) {
	m, src, store := journalModule(t, time.Hour)
	stop := runModule(t, m)
	eventually(t, "startup import did not finish", func() bool { _, ready := m.ReadyInstances(); return ready })
	stop()
	// While ocman is stopped the transcript changes and its hook records it.
	src.snapshots["session"] = historySnapshot("changed while stopped")
	src.entries[0].Version = "v2"
	src.snapshots["session"].Version = "v2"
	restarted := NewModule(m.deps)
	stop = runModule(t, restarted)
	defer stop()
	key := sourceKey("claude")
	eventually(t, "restart did not catch up", func() bool {
		detail, err := store.ReadConversation(t.Context(), key, 10, 0)
		return err == nil && len(detail.Parts) == 1 && detail.Parts[0].Text == "changed while stopped"
	})
}

// Activity hints from another platform carry IDs this journal never wrote.
// They must not turn each streamed token into a full transcript inventory.
func TestJournalModeIgnoresUnknownActivityHints(t *testing.T) {
	m, src, _ := journalModule(t, time.Hour)
	stop := runModule(t, m)
	defer stop()
	eventually(t, "startup import did not finish", func() bool { _, ready := m.ReadyInstances(); return ready })
	src.mu.Lock()
	before := src.inventories
	src.mu.Unlock()
	for i := range 50 {
		m.Observe("", "foreign-"+string(rune('a'+i%26)))
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	src.mu.Lock()
	after := src.inventories
	src.mu.Unlock()
	if after != before {
		t.Fatalf("unknown activity hints ran %d inventories", after-before)
	}
}

// A failing source keeps its backoff while activity hints keep arriving.
func TestJournalModeActivityHintsDoNotResetFailureBackoff(t *testing.T) {
	m, src, _ := journalModule(t, time.Hour)
	var mu sync.Mutex
	failures := 0
	m.deps.OnError = func(string, string, string, error) { mu.Lock(); failures++; mu.Unlock() }
	stop := runModule(t, m)
	defer stop()
	eventually(t, "startup import did not finish", func() bool { _, ready := m.ReadyInstances(); return ready })
	src.mu.Lock()
	src.inventoryErr = errors.New("stat projects: no such file or directory")
	src.mu.Unlock()
	m.Notify("claude", "") // explicit repair: fails and starts the backoff
	eventually(t, "explicit repair did not fail", func() bool { mu.Lock(); defer mu.Unlock(); return failures > 0 })
	for range 200 {
		m.Observe("", "session")
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	got := failures
	mu.Unlock()
	// 100 ms doubling backoff allows only a handful of retries in ~250 ms.
	if got > 6 {
		t.Fatalf("activity hints caused %d failed repairs", got)
	}
}
