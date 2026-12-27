package server

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/state"
)

type compactEventPlatform struct {
	*fakePlatform
	reads atomic.Int32
	rows  map[string]db.Session
}

func (p *compactEventPlatform) SidebarSession(_ context.Context, id string) (*db.Session, error) {
	p.reads.Add(1)
	if row, ok := p.rows[id]; ok {
		return &row, nil
	}
	return &db.Session{ID: id, Platform: string(p.ID()), Title: "committed title", Status: db.StatusWaiting, LastTurnCompletedAt: 42}, nil
}

func TestSessionChangesCarryCompactRows(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	p := &compactEventPlatform{fakePlatform: &fakePlatform{PlatformID: "fake"}}
	reg.Register(p)
	seedPRWatch(t, srv, "fake", "s1", true)
	if err := srv.stateDB.RecordSessionCreator(t.Context(), state.SessionCreator{Platform: "fake", SessionID: "s1", CreatorPlatform: "fake", CreatorSessionID: "parent", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	updates := srv.sessionUpdatesModule()
	if err := updates.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); updates.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	sub, unsub := srv.broadcastHub.subscribe()
	defer unsub()
	sub2, unsub2 := srv.broadcastHub.subscribe()
	defer unsub2()
	for range 100 {
		srv.broadcastSidebarChanged("fake", "s1")
	}
	select {
	case event := <-sub.ch:
		var payload struct {
			Session  *db.Session
			Patch    *db.Session
			Revision uint64
		}
		if err := json.Unmarshal(event.data, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Session == nil || payload.Patch == nil || payload.Session.Title != "committed title" || payload.Revision == 0 {
			t.Fatalf("missing compact snapshot: %s", event.data)
		}
		if payload.Session.Creator == nil || payload.Session.Creator.SessionID != "parent" || payload.Session.BackgroundTaskCount != 1 {
			t.Fatalf("lost row enrichment: %+v", payload.Session)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no compact event")
	}
	<-sub2.ch
	if n := p.reads.Load(); n != 1 {
		t.Fatalf("100 changes / two subscribers made %d compact reads", n)
	}
}

func TestNamedConnectionChangesPreserveCreator(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	eventConnection(t, reg, "cnx_work", "local", "work")
	id := eventCatalogueRow(t, srv, "local", "work")
	if err := srv.stateDB.RecordSessionCreator(t.Context(), state.SessionCreator{
		Platform: "claudecode", SessionID: id, CreatorPlatform: "claudecode", CreatorSessionID: "unrelated", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.stateDB.RecordSessionCreator(t.Context(), state.SessionCreator{
		Platform: "cnx_work", SessionID: id, CreatorPlatform: "cnx_work", CreatorSessionID: "parent", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	updates := srv.sessionUpdatesModule()
	if err := updates.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); updates.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	sub, unsub := srv.broadcastHub.subscribe()
	defer unsub()
	srv.broadcastSidebarChanged("cnx_work", id)
	select {
	case event := <-sub.ch:
		var payload struct{ Session *db.Session }
		if err := json.Unmarshal(event.data, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Session == nil || payload.Session.Platform != "cnx_work" || payload.Session.Creator == nil || payload.Session.Creator.SessionID != "parent" || payload.Session.Creator.Platform != "cnx_work" {
			t.Fatalf("child lost nesting in named connection update: %s", event.data)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no compact event")
	}
}

// Marking a session seen on open republishes its row. The single-row read
// names the native platform, while watches count under the connection.
func TestNamedConnectionChangesKeepPRWatchCount(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	eventConnection(t, reg, "cnx_work", "local", "work")
	id := eventCatalogueRow(t, srv, "local", "work")
	seedPRWatch(t, srv, "cnx_work", id, true)
	updates := srv.sessionUpdatesModule()
	if err := updates.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); updates.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	sub, unsub := srv.broadcastHub.subscribe()
	defer unsub()
	srv.broadcastSidebarChanged("cnx_work", id)
	select {
	case event := <-sub.ch:
		var payload struct{ Session *db.Session }
		if err := json.Unmarshal(event.data, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Session == nil || payload.Session.Platform != "cnx_work" || payload.Session.BackgroundTaskCount != 1 {
			t.Fatalf("watched session lost its background task: %s", event.data)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no compact event")
	}
}

func TestParkedSnapshotCannotOverwriteNewerStatusRevision(t *testing.T) {
	h := newBroadcastHub()
	sub, stop := h.subscribe()
	defer stop()
	for range cap(sub.ch) {
		h.broadcast("filler", []byte(`{}`))
	}
	h.broadcast("ocman.session.changed", []byte(`{"platform":"p","sessionID":"s","revision":10,"patch":{"status":"busy"}}`))
	h.broadcast("ocman.session.changed", []byte(`{"platform":"p","sessionID":"s","revision":5,"patch":{"status":"waiting","title":"old"}}`))
	events := sub.takeBatch()
	var got struct {
		Revision int
		Patch    struct{ Status, Title string }
	}
	if err := json.Unmarshal(events[len(events)-1].data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Revision != 10 || got.Patch.Status != "busy" || got.Patch.Title != "" {
		t.Fatal(got)
	}
}

// A partial event that overtook a full row must not swallow what only the row
// knew, such as a pending prompt: the client is asked to refetch instead.
func TestParkedPartialEventRequestsReadForOvertakenRow(t *testing.T) {
	for name, overtaken := range map[string]string{
		"row":         `{"platform":"p","sessionID":"s","revision":5,"session":{"id":"s"},"patch":{"id":"s","pendingPermission":true}}`,
		"failed read": `{"platform":"p","sessionID":"s","revision":5}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newBroadcastHub()
			sub, stop := h.subscribe()
			defer stop()
			for range cap(sub.ch) {
				h.broadcast("filler", []byte(`{}`))
			}
			h.broadcast("ocman.session.changed", []byte(`{"platform":"p","sessionID":"s","revision":10,"patch":{"title":"new"}}`))
			h.broadcast("ocman.session.changed", []byte(overtaken))
			events := sub.takeBatch()
			if got := string(events[len(events)-1].data); got != `{"platform":"p","revision":10,"sessionID":"s"}` {
				t.Fatal(got)
			}
		})
	}
}

// Regression: a switched conversation's pin is stored under its original
// platform and public ID. The compact row read for its active execution
// carried none, so every live update moved the pinned row out of Pinned
// until the next list refresh put it back.
func TestSwitchedConversationChangesKeepDisplayFlags(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	root, binding := "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	reg.Register(&compactEventPlatform{fakePlatform: &fakePlatform{PlatformID: "test"}})
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	if err := srv.stateDB.PinSession(t.Context(), "old", root); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Hour).UnixMilli()
	if err := srv.stateDB.SnoozeSession(t.Context(), "old", root, until); err != nil {
		t.Fatal(err)
	}
	seedPRWatch(t, srv, "test", root, true)
	updates := srv.sessionUpdatesModule()
	if err := updates.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); updates.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	sub, unsub := srv.broadcastHub.subscribe()
	defer unsub()
	srv.broadcastSidebarChanged("test", binding)
	select {
	case event := <-sub.ch:
		var payload struct{ Session, Patch *db.Session }
		if err := json.Unmarshal(event.data, &payload); err != nil {
			t.Fatal(err)
		}
		for _, row := range []*db.Session{payload.Session, payload.Patch} {
			if row == nil || row.ID != root || !row.Pinned || row.PinnedAt == 0 || row.SnoozedUntil != until || row.BackgroundTaskCount != 1 {
				t.Fatalf("switched conversation lost its display flags: %s", event.data)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no compact event")
	}
}

// The compact overlay is a passive read: a switch holding the single writer
// connection must not stall it into a list invalidation.
func TestSwitchedConversationFlagsDoNotWaitForTheWriter(t *testing.T) {
	srv, _ := newSessionsTestServer(t)
	root, binding := "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	if err := srv.stateDB.PinSession(t.Context(), "old", root); err != nil {
		t.Fatal(err)
	}
	tx, err := srv.stateDB.SQL().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE session_segment SET pending='held' WHERE root=?`, root); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	row := db.Session{ID: binding, Platform: "test", ParentID: binding, Creator: &db.SessionCreator{Platform: "old", SessionID: binding}}
	key, switched, err := srv.committedConversationKey(ctx, binding)
	if err != nil || !switched {
		t.Fatalf("conversation key waited on the writer or failed: %v", err)
	}
	if err := srv.applyConversationRowFlags(ctx, &row, map[string]state.Key{binding: key}); err != nil || !row.Pinned {
		t.Fatalf("overlay waited on the writer or lost the pin: %+v %v", row, err)
	}
	if err := srv.handoffModule().ProjectLineageCommitted(ctx, &row); err != nil || row.ParentID != root || row.Creator == nil || row.Creator.SessionID != root || row.Creator.Platform != "test" {
		t.Fatalf("lineage projection waited on the writer or failed: %+v (creator=%+v) %v", row, row.Creator, err)
	}
}

// Regression: selecting a child of a pinned switched conversation triggers a
// compact sidebar update. If parentId or creator still names the parent's raw
// execution binding (or old platform), the sidebar detaches the child into the
// unpinned section until the next full list refresh reprojects it.
func TestChildOfSwitchedConversationKeepsParentAndCreatorOnLiveUpdates(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	parentRoot := "ocm_00000000-0000-4000-8000-000000000010"
	parentBinding := "ocm_00000000-0000-4000-8000-000000000011"
	nativeChild := "ocm_00000000-0000-4000-8000-000000000012"
	creatorChild := "ocm_00000000-0000-4000-8000-000000000013"
	switchedChildRoot := "ocm_00000000-0000-4000-8000-000000000014"
	switchedChildBinding := "ocm_00000000-0000-4000-8000-000000000015"
	reg.Register(&compactEventPlatform{
		fakePlatform: &fakePlatform{PlatformID: "test"},
		rows: map[string]db.Session{
			nativeChild:          {ID: nativeChild, Platform: "test", ParentID: parentBinding, Status: db.StatusDone},
			creatorChild:         {ID: creatorChild, Platform: "test", Status: db.StatusDone},
			switchedChildBinding: {ID: switchedChildBinding, Platform: "test", Status: db.StatusDone},
		},
	})
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES
		(?,0,?,'old',0,1),(?,1,?,'test',0,NULL),
		(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`,
		parentRoot, parentRoot, parentRoot, parentBinding,
		switchedChildRoot, switchedChildRoot, switchedChildRoot, switchedChildBinding); err != nil {
		t.Fatal(err)
	}
	if err := srv.stateDB.RecordSessionCreator(t.Context(), state.SessionCreator{
		Platform: "test", SessionID: creatorChild, CreatorPlatform: "old", CreatorSessionID: parentBinding, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.stateDB.RecordSessionCreator(t.Context(), state.SessionCreator{
		Platform: "old", SessionID: switchedChildRoot, CreatorPlatform: "old", CreatorSessionID: parentRoot, CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	updates := srv.sessionUpdatesModule()
	if err := updates.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); updates.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	sub, unsub := srv.broadcastHub.subscribe()
	defer unsub()

	readRow := func(id string) db.Session {
		t.Helper()
		srv.broadcastSidebarChanged("test", id)
		select {
		case event := <-sub.ch:
			var payload struct{ Session, Patch *db.Session }
			if err := json.Unmarshal(event.data, &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Session == nil || payload.Patch == nil {
				t.Fatalf("missing compact row for %s: %s", id, event.data)
			}
			return *payload.Session
		case <-time.After(3 * time.Second):
			t.Fatalf("no compact event for %s", id)
			return db.Session{}
		}
	}

	if got := readRow(nativeChild); got.ParentID != parentRoot {
		t.Fatalf("native child parentId = %q, want %q", got.ParentID, parentRoot)
	}
	if got := readRow(creatorChild); got.Creator == nil || got.Creator.SessionID != parentRoot || got.Creator.Platform != "test" {
		t.Fatalf("creator child creator = %+v, want %q on test", got.Creator, parentRoot)
	}
	if got := readRow(switchedChildBinding); got.ID != switchedChildRoot || got.Creator == nil || got.Creator.SessionID != parentRoot || got.Creator.Platform != "test" {
		t.Fatalf("switched child = %+v (creator=%+v), want id=%q creator=%q on test", got, got.Creator, switchedChildRoot, parentRoot)
	}
}
