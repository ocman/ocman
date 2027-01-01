package sessionmodels

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

func newStoredHarness(t *testing.T, db *state.DB) *harness {
	t.Helper()
	h := newHarness(t)
	h.m.store = store{db}
	return h
}

func read(t *testing.T, h *harness, k Key, src *source) *platforms.SessionModelsResponse {
	t.Helper()
	resp, err := h.m.Get(context.Background(), k, src.fetch)
	if err != nil {
		t.Fatalf("Get(%+v): %v", k, err)
	}
	return resp
}

func changed(t *testing.T, h *harness) Key {
	t.Helper()
	select {
	case k := <-h.changes:
		return k
	case <-time.After(5 * time.Second):
		t.Fatal("no change announced")
		return Key{}
	}
}

// detailed is a live list with everything one session or directory can add.
func detailed() *platforms.SessionModelsResponse {
	eligible := true
	return &platforms.SessionModelsResponse{
		HasProviders: true, SessionDefault: "p/a", ProviderDefaults: map[string]string{"p": "a"},
		Models: []platforms.SessionModel{{Provider: "p", ProviderName: "P", Model: "a", ModelName: "A", RecentRank: 1,
			IsSessionDefault: true, IsProviderDefault: true, Reasoning: []string{"high"}, IsDefaultEligible: &eligible}},
	}
}

func TestSavedListSurvivesARestart(t *testing.T) {
	db := statetest.Open(t, Schema)
	src := &source{resp: detailed()}
	read(t, newStoredHarness(t, db), s1, src)

	restarted := newStoredHarness(t, db)
	if got := read(t, restarted, s1, src); !reflect.DeepEqual(got, detailed()) {
		t.Fatalf("after restart = %+v, want the saved list unchanged", got)
	}
	restarted.settle()
	if src.count() != 1 {
		t.Fatalf("platform reads = %d, want none for a fresh saved list", src.count())
	}
}

func TestNewSessionBorrowsTheSavedListAndReadsItsOwn(t *testing.T) {
	tests := []struct {
		name          string
		key           Key
		sameDirectory bool
	}{
		{"same directory", Key{Platform: "opencode", SessionID: "s2", Directory: "/repo"}, true},
		{"other directory", Key{Platform: "opencode", Directory: "/other"}, false},
		{"unknown directory", Key{Platform: "opencode", SessionID: "s2"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newStoredHarness(t, statetest.Open(t, Schema))
			read(t, h, Key{Platform: "opencode", SessionID: "s1", Directory: "/repo"}, &source{resp: detailed()})
			own := &source{resp: models("own")}
			got := read(t, h, tt.key, own)
			if len(got.Models) != 1 || got.Models[0].ModelName != "A" {
				t.Fatalf("borrowed = %+v", got)
			}
			m := got.Models[0]
			if got.SessionDefault != "" || m.IsSessionDefault || m.RecentRank != 0 {
				t.Fatalf("borrowed another session's picks: %+v", got)
			}
			if got.HasProviders != tt.sameDirectory || m.IsProviderDefault != tt.sameDirectory ||
				(m.Reasoning != nil) != tt.sameDirectory || m.IsAvailable == tt.sameDirectory {
				t.Fatalf("directory details = %+v, same directory %v", got, tt.sameDirectory)
			}
			if k := changed(t, h); k != tt.key {
				t.Fatalf("changed = %+v, want %+v", k, tt.key)
			}
			if got := read(t, h, tt.key, own); got.Models[0].Model != "own" {
				t.Fatalf("after refresh = %+v", got)
			}
		})
	}
}

func TestAccountsDoNotShareLists(t *testing.T) {
	h := newStoredHarness(t, statetest.Open(t, Schema))
	read(t, h, Key{Platform: "cnx_work"}, &source{resp: models("work")})
	if got := names(read(t, h, Key{Platform: "cnx_home"}, &source{resp: models("home")})); got[0] != "home" {
		t.Fatalf("home account = %v", got)
	}
}

// A platform that is not running knows only models used before.
func TestListWithoutProvidersIsCompletedAndNotSaved(t *testing.T) {
	h := newStoredHarness(t, statetest.Open(t, Schema))
	dir := Key{Platform: "opencode", Directory: "/repo"}
	h.m.Begin()(context.Background(), dir, detailed())
	history := &source{resp: &platforms.SessionModelsResponse{Models: []platforms.SessionModel{
		{Provider: "old", Model: "x", RecentRank: 1}, {Provider: "p", Model: "a", RecentRank: 2}}}}
	got, err := h.m.Refresh(context.Background(), Key{Platform: "opencode", SessionID: "s2", Directory: "/repo"}, history.fetch)
	if err != nil || len(got.Models) != 2 || got.HasProviders {
		t.Fatalf("completed = %+v, %v", got, err)
	}
	if m := got.Models[1]; m.ModelName != "A" || m.ProviderName != "P" || m.Reasoning == nil || m.RecentRank != 2 {
		t.Fatalf("known details missing: %+v", m)
	}
	empty := &source{resp: &platforms.SessionModelsResponse{Models: []platforms.SessionModel{}}}
	got, err = h.m.Refresh(context.Background(), Key{Platform: "opencode", SessionID: "s3"}, empty.fetch)
	if err != nil || len(got.Models) != 1 || got.Models[0].Model != "a" || got.Models[0].RecentRank != 0 {
		t.Fatalf("empty history = %+v, %v", got, err)
	}
	saved, err := h.m.store.load(context.Background(), "opencode")
	if err != nil || saved.key != dir {
		t.Fatalf("saved = %+v, %v; want the complete list kept", saved, err)
	}
}

// A change made while ocman was stopped or a session was unread must still be
// noticed: the saved list answers, but is not trusted as fresh.
func TestExpireMarksSavedListsStale(t *testing.T) {
	db := statetest.Open(t, Schema)
	h := newStoredHarness(t, db)
	read(t, h, s1, &source{resp: models("old")})
	h.m.Expire()

	restarted := newStoredHarness(t, db)
	src := &source{resp: models("new")}
	if got := names(read(t, restarted, s1, src)); got[0] != "old" {
		t.Fatalf("after Expire = %v, want the saved list at once", got)
	}
	if k := changed(t, restarted); k != s1 {
		t.Fatalf("changed = %+v", k)
	}
}

// A saved list read while Expire is between memory and the database answers at
// once, but must not be taken for fresh.
func TestSavedListReadDuringExpireIsStale(t *testing.T) {
	db := statetest.Open(t, Schema)
	read(t, newStoredHarness(t, db), s1, &source{resp: models("old")})
	h := newStoredHarness(t, db)
	// Hold the only write connection, so Expire stops before its update.
	tx, err := db.SQL().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	expired := make(chan struct{})
	go func() { h.m.Expire(); close(expired) }()
	waitFor(t, func() bool { h.m.mu.Lock(); defer h.m.mu.Unlock(); return h.m.expired > 0 })
	got := make(chan *platforms.SessionModelsResponse, 1)
	src := &source{resp: models("new")}
	go func() {
		resp, _ := h.m.Get(context.Background(), s1, src.fetch)
		got <- resp
	}()
	select {
	case resp := <-got:
		if resp == nil || names(resp)[0] != "old" {
			t.Errorf("list during Expire = %+v, want the saved one", resp)
		}
	case <-time.After(3 * time.Second):
		t.Error("the picker waited for the database writer")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	<-expired
	if k := changed(t, h); k != s1 {
		t.Fatalf("changed = %+v", k)
	}
}

// The saved times cannot be trusted when marking them stale failed.
func TestFailedExpireKeepsSavedListsStale(t *testing.T) {
	db := statetest.Open(t, Schema)
	read(t, newStoredHarness(t, db), s1, &source{resp: models("old")})
	h := newStoredHarness(t, db)
	if _, err := db.SQL().Exec(`CREATE TRIGGER refuse BEFORE UPDATE ON platform_model_list BEGIN SELECT RAISE(ABORT,'refused'); END`); err != nil {
		t.Fatal(err)
	}
	h.m.Expire()
	if got := names(read(t, h, s1, &source{resp: models("new")})); got[0] != "old" {
		t.Fatalf("list = %v, want the saved one at once", got)
	}
	if k := changed(t, h); k != s1 {
		t.Fatalf("changed = %+v", k)
	}

	// Once a later Expire succeeds, lists saved after it are fresh again.
	if _, err := db.SQL().Exec(`DROP TRIGGER refuse`); err != nil {
		t.Fatal(err)
	}
	h.m.Expire()
	h.m.Begin()(context.Background(), s1, models("newest"))
	h.m.mu.Lock()
	delete(h.m.entries, s1) // as if evicted
	h.m.mu.Unlock()
	src := &source{resp: models("unneeded")}
	if got := names(read(t, h, s1, src)); got[0] != "newest" {
		t.Fatalf("list = %v, want the newly saved one", got)
	}
	h.settle()
	if src.count() != 0 {
		t.Fatalf("platform reads = %d, want none for a fresh saved list", src.count())
	}
}

func TestReadStartedBeforeExpireIsSavedAsStale(t *testing.T) {
	db := statetest.Open(t, Schema)
	h := newStoredHarness(t, db)
	store := h.m.Begin()
	h.m.Expire()
	store(context.Background(), s1, models("old"))

	restarted := newStoredHarness(t, db)
	src := &source{resp: models("new")}
	read(t, restarted, s1, src)
	if k := changed(t, restarted); k != s1 {
		t.Fatalf("changed = %+v", k)
	}
}

func TestOlderReadDoesNotReplaceTheSavedList(t *testing.T) {
	s := store{statetest.Open(t, Schema)}
	now := time.UnixMilli(2000)
	for _, step := range []struct {
		at   time.Time
		name string
	}{{now, "new"}, {now.Add(-time.Second), "old"}} {
		if err := s.save(context.Background(), s1, step.at, models(step.name)); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := s.load(context.Background(), "opencode")
	if err != nil || names(saved.resp)[0] != "new" || !saved.fetched.Equal(now) {
		t.Fatalf("saved = %+v, %v", saved, err)
	}
}

func TestUnreadableDatabaseStillReadsThePlatform(t *testing.T) {
	db := statetest.Open(t, Schema)
	for _, value := range []string{"{", "null"} {
		if _, err := db.SQL().Exec(`INSERT OR REPLACE INTO platform_model_list VALUES('opencode','s1','',1,?)`, value); err != nil {
			t.Fatal(err)
		}
		if got := names(read(t, newStoredHarness(t, db), s1, &source{resp: &platforms.SessionModelsResponse{Models: models("a").Models}})); got[0] != "a" {
			t.Fatalf("with saved %q = %v", value, got)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if got := names(read(t, newStoredHarness(t, db), s1, &source{resp: models("a")})); got[0] != "a" {
		t.Fatalf("with a closed database = %v", got)
	}
}
