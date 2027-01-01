package sessionmodels

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state/statetest"
)

var s1 = Key{Platform: "opencode", SessionID: "s1"}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// source is a platform catalog whose answer the test controls.
type source struct {
	mu    sync.Mutex
	calls int
	resp  *platforms.SessionModelsResponse
	err   error
	gate  chan struct{} // when set, fetches wait for it
}

func (s *source) set(resp *platforms.SessionModelsResponse, err error) {
	s.mu.Lock()
	s.resp, s.err = resp, err
	s.mu.Unlock()
}

func (s *source) fetch(ctx context.Context) (*platforms.SessionModelsResponse, error) {
	s.mu.Lock()
	s.calls++
	gate := s.gate
	s.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	return clone(s.resp), nil
}

func (s *source) count() int { s.mu.Lock(); defer s.mu.Unlock(); return s.calls }

func models(names ...string) *platforms.SessionModelsResponse {
	resp := &platforms.SessionModelsResponse{HasProviders: true, ProviderDefaults: map[string]string{"p": names[0]}}
	for _, n := range names {
		resp.Models = append(resp.Models, platforms.SessionModel{Provider: "p", Model: n, IsAvailable: true})
	}
	return resp
}

type harness struct {
	m       *Module
	clock   *clock
	changes chan Key
	cancel  context.CancelFunc
	done    chan struct{}
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{clock: &clock{now: time.Unix(1_700_000_000, 0)}, changes: make(chan Key, 8), done: make(chan struct{})}
	h.m = New(Deps{Now: h.clock.Now, Changed: func(k Key) { h.changes <- k }})
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() { h.m.Run(ctx); close(h.done) }()
	t.Cleanup(func() { cancel(); <-h.done })
	return h
}

// settle waits for background refreshes by stopping the module's workers.
func (h *harness) settle() {
	h.cancel()
	<-h.done
}

func names(resp *platforms.SessionModelsResponse) []string {
	out := []string{}
	for _, m := range resp.Models {
		out = append(out, m.Model)
	}
	return out
}

func get(t *testing.T, h *harness, src *source) *platforms.SessionModelsResponse {
	t.Helper()
	resp, err := h.m.Get(context.Background(), s1, src.fetch)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return resp
}

func TestGetCachesFirstReadAndServesItWhileFresh(t *testing.T) {
	h := newHarness(t)
	src := &source{resp: models("a")}
	if got := names(get(t, h, src)); len(got) != 1 || got[0] != "a" {
		t.Fatalf("first read = %v", got)
	}
	src.set(models("b"), nil)
	h.clock.advance(DefaultMaxAge - time.Second)
	if got := names(get(t, h, src)); got[0] != "a" {
		t.Fatalf("fresh read = %v, want cached a", got)
	}
	h.settle()
	if src.count() != 1 {
		t.Fatalf("platform reads = %d, want 1", src.count())
	}
}

func TestStaleReadAnswersCacheAndAnnouncesChangedRefresh(t *testing.T) {
	h := newHarness(t)
	src := &source{resp: models("a")}
	get(t, h, src)
	src.set(models("a", "b"), nil)
	h.clock.advance(DefaultMaxAge)
	if got := names(get(t, h, src)); len(got) != 1 {
		t.Fatalf("stale read = %v, want cached list", got)
	}
	select {
	case c := <-h.changes:
		if c != s1 {
			t.Fatalf("changed = %v", c)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no change announced")
	}
	if got := names(get(t, h, src)); len(got) != 2 {
		t.Fatalf("after refresh = %v, want refreshed list", got)
	}
	if src.count() != 2 {
		t.Fatalf("platform reads = %d, want 2", src.count())
	}
}

func TestUnchangedRefreshIsSilentAndRestartsMaxAge(t *testing.T) {
	h := newHarness(t)
	src := &source{resp: models("a")}
	get(t, h, src)
	h.clock.advance(DefaultMaxAge)
	get(t, h, src)
	h.settle()
	select {
	case c := <-h.changes:
		t.Fatalf("unexpected change %v", c)
	default:
	}
	// The refresh restarted the clock: still fresh, no further read.
	get(t, h, src)
	if src.count() != 2 {
		t.Fatalf("platform reads = %d, want 2", src.count())
	}
}

func TestStaleReadsShareOneRefresh(t *testing.T) {
	h := newHarness(t)
	src := &source{resp: models("a")}
	get(t, h, src)
	src.mu.Lock()
	src.gate = make(chan struct{})
	src.mu.Unlock()
	h.clock.advance(DefaultMaxAge)
	for range 3 {
		get(t, h, src)
	}
	close(src.gate)
	h.settle()
	if src.count() != 2 {
		t.Fatalf("platform reads = %d, want one refresh", src.count())
	}
}

func TestFailedRefreshKeepsAnsweringAndTriesAgain(t *testing.T) {
	h := newHarness(t)
	src := &source{resp: models("a")}
	get(t, h, src)
	src.set(nil, platforms.ErrRemoteOffline)
	h.clock.advance(DefaultMaxAge)
	get(t, h, src)
	waitFor(t, func() bool { h.m.mu.Lock(); defer h.m.mu.Unlock(); return !h.m.entries[s1].refreshing })
	src.set(models("b"), nil)
	h.clock.advance(retryDelay - time.Second)
	if got := names(get(t, h, src)); got[0] != "a" {
		t.Fatalf("after a failed refresh = %v, want the last known list", got)
	}
	if n := src.count(); n != 2 {
		t.Fatalf("platform reads before the retry delay = %d, want 2", n)
	}
	h.clock.advance(time.Second)
	get(t, h, src)
	if c := <-h.changes; c != s1 {
		t.Fatalf("changed = %v", c)
	}
	if got := names(get(t, h, src)); got[0] != "b" {
		t.Fatalf("after recovery = %v", got)
	}
}

func TestExpireRetriesAFailedRefreshAtOnce(t *testing.T) {
	h := newHarness(t)
	src := &source{resp: models("a")}
	get(t, h, src)
	src.set(nil, platforms.ErrRemoteOffline)
	h.clock.advance(DefaultMaxAge)
	get(t, h, src)
	waitFor(t, func() bool { h.m.mu.Lock(); defer h.m.mu.Unlock(); return !h.m.entries[s1].refreshing })
	src.set(models("b"), nil)
	h.m.Expire()
	get(t, h, src)
	if k := changed(t, h); k != s1 {
		t.Fatalf("changed = %+v", k)
	}
}

// Another client can have the old list open when a preparation finds a new one.
func TestStoredReadAnnouncesOnlyADifferentList(t *testing.T) {
	h := newHarness(t)
	for _, step := range []struct {
		name     string
		announce bool
	}{{"a", false}, {"a", false}, {"b", true}} {
		h.m.Begin()(context.Background(), s1, models(step.name))
		if got := len(h.changes) == 1; got != step.announce {
			t.Fatalf("storing %s announced %v, want %v", step.name, got, step.announce)
		}
	}
}

// A slow preparation can finish after one that started later. Its caller gets
// its own answer, but open pickers keep the newer list.
func TestReadThatStartedEarlierDoesNotReplaceANewerList(t *testing.T) {
	for _, expire := range []bool{false, true} {
		h := newStoredHarness(t, statetest.Open(t, Schema))
		older := h.m.Begin()
		if expire {
			h.m.Expire()
		}
		newer := h.m.Begin()
		newer(context.Background(), s1, models("new"))
		older(context.Background(), s1, models("old"))
		if len(h.changes) != 0 {
			t.Errorf("expire %v: the older list was announced", expire)
		}
		if got := names(get(t, h, &source{resp: models("x")})); got[0] != "new" {
			t.Errorf("expire %v: list = %v, want new", expire, got)
		}
		if saved, err := h.m.store.load(context.Background(), s1.Platform); err != nil || names(saved.resp)[0] != "new" {
			t.Errorf("expire %v: saved = %+v, %v", expire, saved, err)
		}
	}
}

func TestFailedFirstReadIsNotCached(t *testing.T) {
	h := newHarness(t)
	src := &source{err: errors.New("boom")}
	if _, err := h.m.Get(context.Background(), s1, src.fetch); err == nil {
		t.Fatal("want error")
	}
	src.set(models("a"), nil)
	if got := names(get(t, h, src)); got[0] != "a" {
		t.Fatalf("retry = %v", got)
	}
}

func TestExpireKeepsAnsweringAndDistrustsEarlierReads(t *testing.T) {
	h := newHarness(t)
	src := &source{resp: models("a")}
	get(t, h, src)
	gate := make(chan struct{})
	src.mu.Lock()
	src.gate = gate
	src.mu.Unlock()
	h.m.Expire()
	if got := names(get(t, h, src)); got[0] != "a" {
		t.Fatalf("after Expire = %v, want the old list at once", got)
	}
	waitFor(t, func() bool { return src.count() == 2 })
	h.m.Expire() // the running read may predate this change
	close(gate)
	waitFor(t, func() bool { h.m.mu.Lock(); defer h.m.mu.Unlock(); return !h.m.entries[s1].refreshing })
	src.set(models("b"), nil)
	get(t, h, src)
	if c := <-h.changes; c != s1 {
		t.Fatalf("changed = %v", c)
	}
	if got := names(get(t, h, src)); got[0] != "b" {
		t.Fatalf("after refresh = %v, want b", got)
	}
}

func TestCallersGetIndependentCopies(t *testing.T) {
	h := newHarness(t)
	src := &source{resp: models("a")}
	first := get(t, h, src)
	until := time.Now()
	first.Models[0].CooldownUntil = &until
	first.ProviderDefaults["p"] = "x"
	second := get(t, h, src)
	if second.Models[0].CooldownUntil != nil || second.ProviderDefaults["p"] != "a" {
		t.Fatalf("cached list was modified through a returned copy: %+v", second)
	}
}

func TestRefreshAfterShutdownIsNotStarted(t *testing.T) {
	h := newHarness(t)
	src := &source{resp: models("a")}
	get(t, h, src)
	h.settle()
	h.clock.advance(DefaultMaxAge)
	get(t, h, src)
	get(t, h, src)
	if src.count() != 1 {
		t.Fatalf("platform reads after shutdown = %d, want 1", src.count())
	}
	if h.m.Name() == "" {
		t.Fatal("module needs a name")
	}
}

func TestLeastRecentlyReadListIsEvictedPastCapacity(t *testing.T) {
	c := &clock{now: time.Unix(1_700_000_000, 0)}
	m := New(Deps{Now: c.Now, MaxEntries: 2})
	src := &source{resp: models("a")}
	read := func(id string) {
		t.Helper()
		c.advance(time.Second)
		if _, err := m.Get(context.Background(), Key{Platform: "opencode", SessionID: id}, src.fetch); err != nil {
			t.Fatal(err)
		}
	}
	read("s1")
	read("s2")
	read("s1") // s2 is now the least recently read
	read("s3")
	if len(m.entries) != 2 {
		t.Fatalf("entries = %d, want capacity 2", len(m.entries))
	}
	before := src.count()
	read("s1")
	if src.count() != before {
		t.Fatal("recently read s1 was evicted")
	}
	read("s2")
	if src.count() != before+1 {
		t.Fatal("least recently read s2 was kept")
	}
}

func TestRefreshAfterEvictionDoesNotRestoreTheList(t *testing.T) {
	h := newHarness(t)
	h.m.d.MaxEntries = 1
	src := &source{resp: models("a")}
	get(t, h, src)
	gate := make(chan struct{})
	src.mu.Lock()
	src.gate = gate
	src.mu.Unlock()
	h.clock.advance(DefaultMaxAge)
	get(t, h, src) // background refresh of s1 blocks on the gate
	waitFor(t, func() bool { return src.count() == 2 })
	src.mu.Lock()
	src.gate = nil
	src.mu.Unlock()
	if _, err := h.m.Get(context.Background(), Key{Platform: "opencode", SessionID: "s2"}, src.fetch); err != nil {
		t.Fatal(err) // evicts s1
	}
	close(gate)
	h.settle()
	if _, ok := h.m.entries[s1]; ok || len(h.m.entries) != 1 {
		t.Fatalf("evicted list restored: %v", h.m.entries)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestRefreshReadsNowAndFencesOlderBackgroundReads(t *testing.T) {
	h := newHarness(t)
	src := &source{resp: models("a")}
	get(t, h, src)
	gate := make(chan struct{})
	src.mu.Lock()
	src.gate = gate
	src.mu.Unlock()
	h.clock.advance(DefaultMaxAge)
	get(t, h, src) // background refresh waits with the old answer
	waitFor(t, func() bool { return src.count() == 2 })
	src.mu.Lock()
	src.gate = nil
	src.mu.Unlock()
	src.set(models("b"), nil)
	resp, err := h.m.Refresh(context.Background(), s1, src.fetch)
	if err != nil || names(resp)[0] != "b" {
		t.Fatalf("Refresh = %v, %v", resp, err)
	}
	src.set(models("old"), nil)
	close(gate)
	h.settle()
	if got := names(get(t, h, src)); got[0] != "b" {
		t.Fatalf("after older refresh finished = %v, want the explicit refresh", got)
	}
	src.set(nil, errors.New("down"))
	if _, err := h.m.Refresh(context.Background(), s1, src.fetch); err == nil {
		t.Fatal("want error")
	}
	if got := names(get(t, h, src)); got[0] != "b" {
		t.Fatalf("after a failed explicit refresh = %v, want the last known list", got)
	}
}

func TestEmptyListKeepsItsShape(t *testing.T) {
	h := newHarness(t)
	src := &source{resp: &platforms.SessionModelsResponse{Models: []platforms.SessionModel{}}}
	get(t, h, src)
	if resp := get(t, h, src); resp.Models == nil {
		t.Fatal("empty models array became null")
	}
}
