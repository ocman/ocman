package conversationingest

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/tasksvc"
)

// flakyFeed fails every read of the sessions named in broken.
type flakyFeed struct {
	*sequenceFeed
	broken   map[string]error
	attempts int           // failed reads
	gate     chan struct{} // holds back the first connection
}

func (f *flakyFeed) WatchHistory(ctx context.Context, connected func(), change func(platforms.HistoryChange)) error {
	return gatedFeed{fakeFeed: f.fakeFeed, gate: f.gate}.WatchHistory(ctx, connected, change)
}

func (f *flakyFeed) failure(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.broken[id] != nil {
		f.attempts++
	}
	return f.broken[id]
}

func (f *flakyFeed) set(id string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.broken[id] = err
}

func (f *flakyFeed) HistorySequence(ctx context.Context, id string) (int64, bool, error) {
	if err := f.failure(id); err != nil {
		return 0, false, err
	}
	return f.sequenceFeed.HistorySequence(ctx, id)
}

func (f *flakyFeed) HistoryMessages(ctx context.Context, id string, ids []string) (*db.HistorySnapshot, error) {
	if err := f.failure(id); err != nil {
		return nil, err
	}
	return f.sequenceFeed.HistoryMessages(ctx, id, ids)
}

func (f *flakyFeed) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	if err := f.failure(id); err != nil {
		return nil, err
	}
	return f.sequenceFeed.HistorySnapshot(ctx, id)
}

func (f *flakyFeed) scans() [2]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return [2]int{f.inventories, f.listings}
}

// reply publishes one new reply in a session at the given sequence.
func (f *flakyFeed) reply(session, message string, seq int64) platforms.HistoryChange {
	f.mu.Lock()
	defer f.mu.Unlock()
	next := *f.snapshots[session]
	next.Messages = append(append([]db.Message{}, next.Messages...), db.Message{ID: message, SessionID: session, TimeCreated: seq,
		Data: json.RawMessage(`{"role":"assistant","finish":"stop"}`)})
	next.Parts = append(append([]db.Part{}, next.Parts...), db.Part{ID: message + "-text", SessionID: session, MessageID: message,
		Data: json.RawMessage(`{"type":"text","text":"` + message + `"}`)})
	f.snapshots[session] = &next
	f.sequences[session] = seq
	return platforms.HistoryChange{SessionID: session, Seq: seq, MessageIDs: []string{message}}
}

func newFlakyFeed(sessions ...string) *flakyFeed {
	f := &flakyFeed{sequenceFeed: &sequenceFeed{fakeFeed: newFakeFeed()}, broken: map[string]error{}}
	f.entries, f.snapshots, f.sequences = nil, map[string]*db.HistorySnapshot{}, map[string]int64{}
	for _, id := range sessions {
		s := historySnapshot("initial")
		s.Session.ID = id
		for i := range s.Messages {
			s.Messages[i].ID, s.Messages[i].SessionID = id+"-"+s.Messages[i].ID, id
		}
		for i := range s.Parts {
			s.Parts[i].ID, s.Parts[i].MessageID, s.Parts[i].SessionID = id+"-"+s.Parts[i].ID, id+"-"+s.Parts[i].MessageID, id
		}
		f.entries = append(f.entries, db.HistoryEntry{ID: id, Version: "v1"})
		f.snapshots[id], f.sequences[id] = s, 1
	}
	return f
}

func flakyWorker(t *testing.T, f *flakyFeed) (*sourceWorker, *statev2.DB) {
	t.Helper()
	w, store := feedImporter(t, f.fakeFeed)
	w.source.Reader, w.feed = f, f
	return w, store
}

// expireSessionRetries makes every backed-off session due.
func expireSessionRetries(w *sourceWorker) {
	for id, retry := range w.sessionRetries {
		retry.next = time.Time{}
		w.sessionRetries[id] = retry
	}
}

func sessionReceipt(t *testing.T, store *statev2.DB, m *Module, id string) string {
	t.Helper()
	got, err := store.SourceValue(t.Context(), m.instanceFor("feed"), readReadyPrefix+id)
	if err != nil {
		return ""
	}
	return got
}

// One session whose targeted read failed made the next retry list every
// sequence and the full inventory, and its backoff paused every other session.
func TestFailedSessionRetriesWithoutSourceWideCatchUp(t *testing.T) {
	f := newFlakyFeed("a", "b", "c")
	store, err := statev2.Open(t.TempDir() + "/statev2.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	m := NewModule(Deps{Store: store, OwnerID: "owner", PollInterval: time.Hour, Debounce: time.Millisecond, ReadTimeout: time.Second,
		Sources: []Source{{AdapterID: "feed", Reader: f}}})
	f.gate = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	var done sync.WaitGroup
	defer done.Wait()
	defer cancel()
	done.Go(func() { m.Run(ctx) })
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	// Support probe, startup catch-up and the catch-up of the first connection.
	waitFor("sessions were not imported", func() bool { return sessionReceipt(t, store, m, "c") == "seq:1" })
	close(f.gate)
	waitFor("source did not settle", func() bool { return f.scans() == [2]int{2, 3} })

	f.set("b", errors.New("transcript locked"))
	f.changes <- f.reply("b", "b-reply", 2)
	attempts := func() int { f.mu.Lock(); defer f.mu.Unlock(); return f.attempts }
	waitFor("failing session was not retried", func() bool { return attempts() >= 3 })
	// The failing session is now backing off; its healthy neighbour is not.
	for seq := int64(2); seq < 6; seq++ {
		f.changes <- f.reply("a", "a-reply-"+string(rune('0'+seq)), seq)
		waitFor("healthy session stopped ingesting", func() bool {
			return sessionReceipt(t, store, m, "a") == db.SequenceVersion(seq, true)
		})
	}
	if got := sessionReceipt(t, store, m, "b"); got == "seq:2" {
		t.Fatalf("failing session advanced to %q", got)
	}
	if _, ready := m.ReadyInstances(); ready {
		t.Fatal("source reported ready while a session is behind")
	}
	f.set("b", nil)
	waitFor("recovered session was not applied", func() bool { return sessionReceipt(t, store, m, "b") == "seq:2" })
	page, err := store.ReadConversation(t.Context(), statev2.Key{InstanceID: m.instanceFor("feed"), SessionID: "b"}, 30, 0)
	if err != nil || page.Messages[len(page.Messages)-1].ID != "b-reply" {
		t.Fatalf("retry lost the pending message: %+v %v", page, err)
	}
	if got := f.scans(); got != [2]int{2, 3} {
		t.Fatalf("session retries scanned the whole source: inventories, listings = %v, want [2 3]", got)
	}
}

// A session that fails inside a catch-up does not repeat the catch-up: every
// other session was compared and read. Import completion still waits for it.
func TestCatchUpRetriesOnlyItsFailedSessions(t *testing.T) {
	f := newFlakyFeed("a", "b", "c")
	w, store := flakyWorker(t, f)
	completed := 0
	w.module.deps.OnInitialImport = func(context.Context, string, []statev2.Session) error { completed++; return nil }
	f.set("b", errors.New("transcript locked"))
	w.enqueue(f.reply("a", "a-reply", 2))
	w.drainFeed(t.Context())
	scans := f.scans()
	if got := sessionReceipt(t, store, w.module, "a"); got != "seq:2" {
		t.Fatalf("healthy session = %q", got)
	}
	if completed != 0 || w.feedState.catchUp {
		t.Fatalf("partial import: completed=%d catchUp=%v", completed, w.feedState.catchUp)
	}
	f.set("b", nil)
	expireSessionRetries(w)
	w.drainFeed(t.Context())
	if got := sessionReceipt(t, store, w.module, "b"); got != "seq:1" || completed != 1 {
		t.Fatalf("recovered session = %q, completed = %d", got, completed)
	}
	if got := f.scans(); got != scans {
		t.Fatalf("retry scanned the whole source: %v -> %v", scans, got)
	}
	w.feedState.connected = true
	w.feedTick()
	if _, ready := w.module.ReadyInstances(); !ready {
		t.Fatal("recovered source is not ready")
	}
}

func TestSessionRetryKeepsHintsAndRecordsFailureOnce(t *testing.T) {
	f := newFlakyFeed("a", "b", "c")
	w, _ := flakyWorker(t, f)
	tasks := taskManager(t, w.module)
	w.drainFeed(t.Context())
	failed := func() int { return len(listTasks(t, tasks, tasksvc.Failed, "")) }
	f.set("a", errors.New("a locked"))
	f.set("b", errors.New("b locked"))
	w.module.Notify("feed", "a") // explicit repair without a sequence change
	w.enqueue(platforms.HistoryChange{SessionID: "b", Seq: 2, Resync: true, MessageIDs: []string{"x"}})
	w.drainFeed(t.Context())
	want := failed()
	if want == 0 {
		t.Fatal("failure was not recorded")
	}
	// Different sessions coming due in different drains are not new failures.
	for i := range 6 {
		id := []string{"a", "b"}[i%2]
		h := w.sessionRetries[id]
		h.next = time.Time{}
		w.sessionRetries[id] = h
		w.drainFeed(t.Context())
	}
	if got := failed(); got != want {
		t.Fatalf("retries recorded %d more failures", got-want)
	}
	if force, ok := w.dirty["a"]; !ok || !force {
		t.Fatalf("explicit repair hint lost: %v", w.dirty)
	}
	if delay := w.sessionRetries["a"].delay; delay != 800*time.Millisecond {
		t.Fatalf("a backs off %v after four failures", delay)
	}
	if c := w.feedState.pending["b"]; c == nil || c.Seq != 2 || !c.Resync || len(c.MessageIDs) != 1 {
		t.Fatalf("pending change lost: %+v", c)
	}
	w.feedState.connected = true
	w.feedTick()
	if w.lastFailure == "" || w.feedState.catchUp {
		t.Fatalf("failing sessions: lastFailure=%q catchUp=%v", w.lastFailure, w.feedState.catchUp)
	}
}

// A hint for a session the source does not list can never be read. Only an
// inventory proves that, so a lasting failure earns one on the slow schedule.
func TestLastingSessionFailureIsSettledByScheduledCatchUp(t *testing.T) {
	f := newFlakyFeed("a")
	w, _ := flakyWorker(t, f)
	w.drainFeed(t.Context())
	w.feedState.connected = true
	f.set("foreign", platforms.ErrHistoryUnavailable)
	w.module.Observe("feed", "foreign")
	w.drainFeed(t.Context())
	scans := f.scans()
	w.feedTick()
	expireSessionRetries(w)
	w.drainFeed(t.Context())
	if got := f.scans(); got != scans {
		t.Fatalf("early retry scanned the source: %v -> %v", scans, got)
	}
	w.deferredRetry.next = time.Now().Add(-time.Second)
	w.feedTick()
	w.drainFeed(t.Context())
	if w.lastFailure != "" || len(w.sessionRetries) != 0 || len(w.dirty) != 0 || !w.deferredRetry.next.IsZero() {
		t.Fatalf("absent session still queued: %q %v %v", w.lastFailure, w.sessionRetries, w.dirty)
	}
	if _, ready := w.module.ReadyInstances(); !ready {
		t.Fatal("settled source is not ready")
	}
}

func TestSourceFailureStillRequestsCatchUp(t *testing.T) {
	f := newFlakyFeed("a")
	w, _ := flakyWorker(t, f)
	w.drainFeed(t.Context())
	f.mu.Lock()
	f.identityErr = errors.New("source offline")
	f.mu.Unlock()
	w.enqueue(f.reply("a", "a-reply", 2))
	if w.drainFeed(t.Context()) {
		t.Fatal("unavailable source reported a usable drain")
	}
	if !w.feedState.catchUp || w.feedState.pending["a"] == nil {
		t.Fatalf("source failure: catchUp=%v pending=%v", w.feedState.catchUp, w.feedState.pending)
	}
}

// A requested read bypasses its session's backoff, even when that session's
// own hint is the only queued work.
func TestRequestedReadBypassesSessionBackoff(t *testing.T) {
	f := newFlakyFeed("a")
	w, _ := flakyWorker(t, f)
	w.drainFeed(t.Context())
	f.set("a", errors.New("transcript locked"))
	w.module.Notify("feed", "a")
	w.drainFeed(t.Context())
	w.sessionRetries["a"] = retryBackoff{next: time.Now().Add(time.Hour), delay: time.Second}
	f.set("a", nil)
	ticket := w.module.nextReadTicket("feed", "a")
	w.module.requestRead("feed", "a")
	w.drainFeed(t.Context())
	if got := w.module.readValidated[[2]string{"feed", "a"}]; got != ticket {
		t.Fatalf("requested read waited for the backoff: validated %d, want %d", got, ticket)
	}
	if w.lastFailure != "" || len(w.sessionRetries) != 0 {
		t.Fatalf("served session still failing: %q %v", w.lastFailure, w.sessionRetries)
	}
}

// The feed does not replay downtime. After a failed catch-up read, an event
// naming only a newer message must not acknowledge the messages missed before.
func TestFailedCatchUpReadStaysFullAfterNamedEvent(t *testing.T) {
	f := newFlakyFeed("a")
	w, store := flakyWorker(t, f)
	w.drainFeed(t.Context())
	f.reply("a", "missed", 2) // no event: the feed was down
	f.set("a", errors.New("transcript locked"))
	w.feedState.catchUp = true
	w.drainFeed(t.Context())
	f.set("a", nil)
	w.enqueue(f.reply("a", "named", 3))
	expireSessionRetries(w)
	w.drainFeed(t.Context())
	page, err := store.ReadConversation(t.Context(), statev2.Key{InstanceID: w.instance.ID, SessionID: "a"}, 30, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range page.Messages {
		ids = append(ids, m.ID)
	}
	if len(ids) != 3 || ids[1] != "missed" || ids[2] != "named" {
		t.Fatalf("messages after recovery = %v", ids)
	}
	if _, ready := w.module.ReadyInstances(); !ready {
		t.Fatal("recovered source is not ready")
	}
}

// Sessions that failed one by one and then together in a scheduled catch-up,
// for the same reasons, are not a new failure.
func TestScheduledCatchUpDoesNotRecordKnownFailures(t *testing.T) {
	f := newFlakyFeed("a", "b")
	w, _ := flakyWorker(t, f)
	tasks := taskManager(t, w.module)
	w.drainFeed(t.Context())
	w.feedState.connected = true
	for _, id := range []string{"a", "b"} {
		f.set(id, errors.New(id+" locked"))
		f.mu.Lock()
		f.sequences[id] = 2
		f.mu.Unlock()
		w.enqueue(platforms.HistoryChange{SessionID: id, Seq: 2, Resync: true})
		w.drainFeed(t.Context())
	}
	want := len(listTasks(t, tasks, tasksvc.Failed, ""))
	scans := f.scans()
	w.deferredRetry.next = time.Now().Add(-time.Second)
	w.feedTick()
	w.drainFeed(t.Context())
	if f.scans() == scans {
		t.Fatal("scheduled catch-up did not run")
	}
	if got := len(listTasks(t, tasks, tasksvc.Failed, "")); want == 0 || got != want {
		t.Fatalf("failure receipts %d -> %d", want, got)
	}
}
