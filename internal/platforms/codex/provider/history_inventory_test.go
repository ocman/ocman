package codexprovider

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/conversationingest"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/platforms/codex/appserver/codextest"
	"github.com/ocman/ocman/internal/statev2"
)

// threadStore answers thread/list like Codex: newest update first, then the
// highest ID, with a cursor that names the last row. Update times order rows by
// millisecond but are reported in seconds.
type threadStore struct {
	fakeHistory
	rows     map[string]*storedThread
	requests int
	onPage   func(request int) // runs after a page is read, before it is returned
	pageErr  func(request int) error
}

type storedThread struct {
	ms       int64
	name     string
	archived bool
}

func newThreadStore(n int) *threadStore {
	s := &threadStore{rows: map[string]*storedThread{}}
	old := time.Now().Add(-240 * time.Hour).UnixMilli()
	for i := range n {
		s.rows[threadID(i)] = &storedThread{ms: old + int64(i)*60_000, archived: i%10 == 9}
	}
	return s
}

func threadID(i int) string { return fmt.Sprintf("thread-%05d", i) }

func (s *threadStore) thread(id string) codexappserver.Thread {
	row := s.rows[id]
	return codexappserver.Thread{ID: id, Name: row.name, Preview: "question", Cwd: "/repo", UpdatedAt: row.ms / 1000, CreatedAt: 1}
}

func (s *threadStore) ListThreadsPage(_ context.Context, p codexappserver.ThreadListParams) ([]codexappserver.Thread, string, error) {
	if len(p.SourceKinds) == 0 || p.Archived == nil || p.SortKey != "updated_at" || p.SortDirection != "desc" {
		return nil, "", errors.New("inventory must ask for every source and archive state, newest first")
	}
	s.requests++
	if s.pageErr != nil {
		if err := s.pageErr(s.requests); err != nil {
			return nil, "", err
		}
	}
	type position struct {
		ms int64
		id string
	}
	var all []position
	for id, row := range s.rows {
		if row.archived == *p.Archived {
			all = append(all, position{row.ms, id})
		}
	}
	newest := func(a, b position) int { return cmp.Or(cmp.Compare(b.ms, a.ms), cmp.Compare(b.id, a.id)) }
	slices.SortFunc(all, newest)
	if p.Cursor != "" {
		ms, id, _ := cutCursor(p.Cursor)
		all = slices.DeleteFunc(all, func(at position) bool { return newest(at, position{ms, id}) <= 0 })
	}
	limit, next := cmp.Or(p.Limit, 25), ""
	if len(all) > limit {
		all = all[:limit]
		next = fmt.Sprintf("%d|%s", all[limit-1].ms, all[limit-1].id)
	}
	threads := make([]codexappserver.Thread, len(all))
	for i, at := range all {
		threads[i] = s.thread(at.id)
	}
	if s.onPage != nil {
		s.onPage(s.requests)
	}
	return threads, next, nil
}

func cutCursor(cursor string) (int64, string, error) {
	var id string
	var ms int64
	_, err := fmt.Sscanf(cursor, "%d|%s", &ms, &id)
	return ms, id, err
}

func (s *threadStore) ListThreads(ctx context.Context, p codexappserver.ThreadListParams) ([]codexappserver.Thread, error) {
	p.Limit = cmp.Or(p.Limit, 100)
	var out []codexappserver.Thread
	for {
		threads, next, err := s.ListThreadsPage(ctx, p)
		if err != nil {
			return nil, err
		}
		out = append(out, threads...)
		if next == "" {
			return out, nil
		}
		p.Cursor = next
	}
}

func (s *threadStore) ReadThread(_ context.Context, id string, _ bool) (*codexappserver.Thread, error) {
	if s.rows[id] == nil {
		return nil, notLoaded
	}
	t := s.thread(id)
	return &t, nil
}

func (s *threadStore) touch(id string) { s.rows[id].ms = time.Now().UnixMilli() }

// primed returns a reader whose complete inventory was taken a poll ago.
func primed(t testing.TB, s *threadStore) *HistoryReader {
	t.Helper()
	h := &HistoryReader{Client: s}
	entries, complete, err := h.RecentInventory(t.Context())
	if err != nil || !complete || len(entries) != len(s.rows) {
		t.Fatalf("first inventory = %d entries, complete %v, %v", len(entries), complete, err)
	}
	h.inventory.listedAt = time.Now().Add(-30 * time.Second)
	s.requests = 0
	return h
}

func recent(t testing.TB, h *HistoryReader) map[string]string {
	t.Helper()
	entries, complete, err := h.RecentInventory(t.Context())
	if err != nil || complete {
		t.Fatalf("recent inventory: complete %v, %v", complete, err)
	}
	return byID(t, entries)
}

func byID(t testing.TB, entries []db.HistoryEntry) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, e := range entries {
		if _, dup := out[e.ID]; dup || e.ID == "" {
			t.Fatalf("empty or duplicate identity %q", e.ID)
		}
		out[e.ID] = e.Version
	}
	return out
}

func TestRecentInventoryWithoutChangesReadsOnePagePerList(t *testing.T) {
	s := newThreadStore(3000)
	h := primed(t, s)
	before, _, _ := h.inventory.read()
	got := recent(t, h)
	if s.requests != 2 || len(got) != 3000 {
		t.Fatalf("idle poll took %d requests and listed %d threads", s.requests, len(got))
	}
	for id, version := range before {
		if got[id] != version {
			t.Fatalf("%s changed from %q to %q", id, version, got[id])
		}
	}
}

func TestRecentInventoryFindsChanges(t *testing.T) {
	s := newThreadStore(300)
	h := primed(t, s)
	before := recent(t, h)
	s.touch(threadID(3))
	s.rows["new"] = &storedThread{ms: time.Now().UnixMilli()}
	s.rows["new-archived"] = &storedThread{ms: time.Now().UnixMilli(), archived: true}
	entries, _, err := h.RecentInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := byID(t, entries)
	if len(got) != 302 || got[threadID(3)] == before[threadID(3)] || got["new"] == "" || got["new-archived"] == "" {
		t.Fatalf("changes missed: %d threads, %q", len(got), got[threadID(3)])
	}
	if got[threadID(4)] != before[threadID(4)] {
		t.Fatal("unchanged thread got another version")
	}
	// Changed threads come first, so an import reads the newest ones first.
	if first := []string{entries[0].ID, entries[1].ID, entries[2].ID}; !slices.Contains(first, threadID(3)) || !slices.Contains(first, "new") {
		t.Fatalf("changed threads are not first: %v", first)
	}
}

func TestDeletedThreadStaysUntilCompleteInventory(t *testing.T) {
	s := newThreadStore(300)
	h := primed(t, s)
	delete(s.rows, threadID(299))
	if _, listed := recent(t, h)[threadID(299)]; !listed {
		t.Fatal("a partial listing dropped a thread")
	}
	h.inventory.completeAt = time.Now().Add(-completeInventoryInterval)
	entries, complete, err := h.RecentInventory(t.Context())
	if err != nil || !complete || len(entries) != 299 {
		t.Fatalf("due inventory = %d entries, complete %v, %v", len(entries), complete, err)
	}
	if _, listed := recent(t, h)[threadID(299)]; listed {
		t.Fatal("the deleted thread came back")
	}
}

// Archiving keeps the update time; unarchiving sets it to now. A rename by
// another process keeps it, so only a complete inventory finds that.
func TestArchiveUnarchiveAndRename(t *testing.T) {
	s := newThreadStore(300)
	h := primed(t, s)
	before := recent(t, h)
	s.rows[threadID(3)].archived = true
	if got := recent(t, h); len(got) != 300 || got[threadID(3)] != before[threadID(3)] {
		t.Fatalf("archiving changed the inventory: %d %q", len(got), got[threadID(3)])
	}
	s.rows[threadID(9)].archived = false
	s.touch(threadID(9))
	if got := recent(t, h); len(got) != 300 || got[threadID(9)] == before[threadID(9)] {
		t.Fatal("unarchived thread not found")
	}
	s.rows[threadID(4)].name = "renamed"
	if got := recent(t, h); got[threadID(4)] != before[threadID(4)] {
		t.Fatal("test premise: a rename does not move the update time")
	}
	entries, err := h.Inventory(t.Context())
	if err != nil || byID(t, entries)[threadID(4)] == before[threadID(4)] {
		t.Fatalf("complete inventory missed a rename: %v", err)
	}
}

// Ocman imports a rename it made at once. The next poll must agree with that
// import, or it would read the thread again on every poll.
func TestSnapshotUpdatesTheKnownVersion(t *testing.T) {
	s := newThreadStore(300)
	h := primed(t, s)
	s.rows[threadID(4)].name = "renamed"
	snapshot, err := h.Snapshot(t.Context(), threadID(4))
	if err != nil {
		t.Fatal(err)
	}
	if got := recent(t, h); got[threadID(4)] != snapshot.Version {
		t.Fatalf("inventory version %q, imported %q", got[threadID(4)], snapshot.Version)
	}
}

// More threads than one page share a timestamp. The changed one sorts last, so
// the first page holds only known versions.
func TestSameTimestampAcrossPageBoundary(t *testing.T) {
	s := newThreadStore(300)
	now := time.Now().UnixMilli()
	for i := 100; i < 100+recentPage+5; i++ {
		s.rows[threadID(i)].ms, s.rows[threadID(i)].archived = now, false
	}
	h := primed(t, s)
	h.inventory.listedAt = time.UnixMilli(now)
	before := recent(t, h)
	s.rows[threadID(50)].ms = now // lowest ID of the group
	if got := recent(t, h); got[threadID(50)] == before[threadID(50)] {
		t.Fatal("change behind a page of known threads was missed")
	}
}

func TestSameTimestampChangesSpanPages(t *testing.T) {
	s := newThreadStore(300)
	h := primed(t, s)
	before := recent(t, h)
	now := time.Now().UnixMilli()
	for i := range 130 {
		s.rows[threadID(i)].ms = now
	}
	got := recent(t, h)
	for i := range 130 {
		if got[threadID(i)] == before[threadID(i)] {
			t.Fatalf("missed %s", threadID(i))
		}
	}
}

func TestChangeWhilePaging(t *testing.T) {
	t.Run("recent", func(t *testing.T) {
		s := newThreadStore(300)
		h := primed(t, s)
		before := recent(t, h)
		for i := range 60 {
			s.touch(threadID(200 + i))
		}
		s.requests = 0
		s.onPage = func(request int) {
			if request == 1 {
				s.touch(threadID(1)) // moves ahead of the cursor
			}
		}
		recent(t, h)
		if got := recent(t, h); got[threadID(1)] == before[threadID(1)] {
			t.Fatal("the next poll missed a thread that moved while paging")
		}
	})
	t.Run("complete", func(t *testing.T) {
		s := newThreadStore(300)
		h := primed(t, s)
		s.onPage = func(request int) {
			switch request {
			case 1:
				s.touch(threadID(1)) // on a later page, moves to the first
			case 3: // the active list is done; unarchive before the archived one
				s.rows[threadID(9)].archived = false
				s.touch(threadID(9))
			}
		}
		entries, err := h.Inventory(t.Context())
		if err != nil || len(byID(t, entries)) != 300 {
			t.Fatalf("a moving thread looked deleted: %d, %v", len(entries), err)
		}
	})
	t.Run("archived between lists", func(t *testing.T) {
		s := newThreadStore(300)
		h := primed(t, s)
		s.touch(threadID(1))
		s.onPage = func(request int) {
			if request == 2 {
				s.rows[threadID(1)].archived = true
				s.rows[threadID(1)].name = "other version"
			}
		}
		if got := recent(t, h); len(got) != 300 { // byID rejects duplicates
			t.Fatalf("listed %d threads", len(got))
		}
	})
}

func TestFailedRecentInventoryRecordsNothing(t *testing.T) {
	s := newThreadStore(300)
	h := primed(t, s)
	before := recent(t, h)
	for i := range 60 {
		s.touch(threadID(i))
	}
	offline := errors.New("offline")
	s.requests = 0
	s.pageErr = func(request int) error {
		if request == 2 {
			return offline
		}
		return nil
	}
	if entries, complete, err := h.RecentInventory(t.Context()); !errors.Is(err, offline) || complete || entries != nil {
		t.Fatalf("failed listing = %d entries, %v, %v", len(entries), complete, err)
	}
	s.pageErr = nil
	got := recent(t, h)
	for i := range 60 {
		if got[threadID(i)] == before[threadID(i)] {
			t.Fatalf("missed %s after a failed poll", threadID(i))
		}
	}
	for _, failing := range []int{1, 5} { // first listing, and the one confirming an absence
		delete(s.rows, threadID(299-failing))
		s.requests = 0
		s.pageErr = func(request int) error {
			if request == failing {
				return offline
			}
			return nil
		}
		if _, err := h.Inventory(t.Context()); !errors.Is(err, offline) {
			t.Fatalf("complete listing hid a failure at request %d: %v", failing, err)
		}
	}
}

type repeatingCursor struct{ *threadStore }

func (repeatingCursor) ListThreadsPage(context.Context, codexappserver.ThreadListParams) ([]codexappserver.Thread, string, error) {
	return []codexappserver.Thread{{ID: "ephemeral", Ephemeral: true, UpdatedAt: time.Now().Unix()}}, "same", nil
}

func TestRecentInventoryRejectsRepeatedCursor(t *testing.T) {
	s := newThreadStore(30)
	h := primed(t, s)
	h.Client = repeatingCursor{s}
	if _, _, err := h.RecentInventory(t.Context()); err == nil {
		t.Fatal("accepted a repeated cursor")
	}
}

// ingestedThreads exposes the reader to the real ingestion worker.
type ingestedThreads struct{ *HistoryReader }

func (ingestedThreads) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: "codex", SourceKey: "fake-home"}, nil
}
func (r ingestedThreads) HistoryInventory(ctx context.Context) ([]db.HistoryEntry, error) {
	return r.Inventory(ctx)
}
func (r ingestedThreads) HistoryRecentInventory(ctx context.Context) ([]db.HistoryEntry, bool, error) {
	return r.RecentInventory(ctx)
}
func (r ingestedThreads) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	return r.Snapshot(ctx, id)
}

// The regression test for the 30-second poll: once imported, unchanged history
// must not be listed in full again.
func TestPollingDoesNotListEveryThread(t *testing.T) {
	c, server := listServer(t, 300)
	store, err := statev2.Open(filepath.Join(t.TempDir(), "statev2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	m := conversationingest.NewModule(conversationingest.Deps{Store: store, OwnerID: "owner", PollInterval: 5 * time.Millisecond,
		BackfillDutyPercent: 100, Sources: []conversationingest.Source{{AdapterID: "codex", Reader: ingestedThreads{&HistoryReader{Client: c}}}}})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	instance := statev2.SourceInstanceID("owner", "codex", "fake-home")
	waitFor("history was not imported", func() bool {
		rows, err := store.Sessions(t.Context(), instance)
		return err == nil && len(rows) == 300
	})
	lists := func() (total, later int) {
		for _, call := range server.Calls() {
			if call.Method == codexappserver.MethodThreadList {
				var p codexappserver.ThreadListParams
				_ = json.Unmarshal(call.Params, &p)
				total++
				if p.Cursor != "" {
					later++
				}
			}
		}
		return total, later
	}
	total, later := lists()
	waitFor("polling stopped", func() bool { now, _ := lists(); return now >= total+20 })
	if _, now := lists(); now != later {
		t.Fatalf("unchanged polls read %d pages beyond the first", now-later)
	}
}

// listServer is a fake app-server with n unchanged threads, a tenth archived.
func listServer(t testing.TB, n int) (*codexappserver.Client, *codextest.Server) {
	t.Helper()
	s := newThreadStore(n)
	lists := map[bool][]codexappserver.Thread{}
	for _, archived := range []bool{false, true} {
		threads, err := s.ListThreads(t.Context(), inventoryParams(archived))
		if err != nil {
			t.Fatal(err)
		}
		lists[archived] = threads
	}
	server, pipes := codextest.New(t)
	server.Handle(codexappserver.MethodThreadList, func(raw json.RawMessage) (any, error) {
		var p codexappserver.ThreadListParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		threads, start := lists[*p.Archived], 0
		if p.Cursor != "" {
			start, _ = strconv.Atoi(p.Cursor)
		}
		end := min(start+cmp.Or(p.Limit, 25), len(threads))
		out := map[string]any{"data": threads[start:end]}
		if end < len(threads) {
			out["nextCursor"] = strconv.Itoa(end)
		}
		return out, nil
	})
	server.Handle(codexappserver.MethodThreadRead, func(raw json.RawMessage) (any, error) {
		var p codexappserver.ThreadReadParams
		_ = json.Unmarshal(raw, &p)
		return map[string]any{"thread": s.thread(p.ThreadID)}, nil
	})
	empty := func(json.RawMessage) (any, error) { return map[string]any{"data": []any{}}, nil }
	server.Handle(codexappserver.MethodThreadTurns, empty)
	server.Handle(codexappserver.MethodThreadItems, empty)
	c, err := codexappserver.Attach(t.Context(), pipes.Reader, pipes.Writer, codexappserver.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, server
}

// BenchmarkHistoryInventory compares one complete listing with one idle poll
// over a fake app-server, whose own share of the cost is included.
func BenchmarkHistoryInventory(b *testing.B) {
	for _, n := range []int{300, 3000} {
		c, server := listServer(b, n)
		h := &HistoryReader{Client: c}
		if _, err := h.Inventory(b.Context()); err != nil {
			b.Fatal(err)
		}
		run := func(name string, list func(context.Context) error) {
			b.Run(fmt.Sprintf("%s/threads%d", name, n), func(b *testing.B) {
				before := len(server.Calls())
				b.ReportAllocs()
				for b.Loop() {
					if err := list(b.Context()); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(len(server.Calls())-before)/float64(b.N), "requests/op")
			})
		}
		run("complete", func(ctx context.Context) error { _, err := h.Inventory(ctx); return err })
		run("idle", func(ctx context.Context) error { _, _, err := h.RecentInventory(ctx); return err })
	}
}
