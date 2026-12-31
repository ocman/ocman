package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sessionhandoff"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

func TestMCPHandoffLookupCancellationReleasesLock(t *testing.T) {
	s, _ := canonicalHTTPFixture(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	svc := sessionMCPService{server: s}
	if _, err := svc.SendSessionMessage(ctx, "test", root, "hello"); err == nil {
		t.Fatal("expected cancellation")
	}
	release, ok := s.handoffModule().Lock(root)
	if !ok {
		t.Fatal("leaked conversation lock")
	}
	release()
}

func TestSwitchedMCPListToGet(t *testing.T) {
	core := statetest.Open(t, ModuleSchemas()...)
	cat, err := sessioncatalog.New(core)
	if err != nil {
		t.Fatal(err)
	}
	native := &canonicalMetadataNative{fakePlatform: &fakePlatform{PlatformID: "opencode", SessionList: []db.Session{{ID: "native", Directory: "/repo"}}}}
	history := statev2test.Open(t)
	adapter, err := owned.New(t.Context(), native, cat, history, "owner")
	if err != nil {
		t.Fatal(err)
	}
	reg := platforms.NewRegistry()
	reg.Register(adapter)
	if err := reg.EnableCanonicalSessions(); err != nil {
		t.Fatal(err)
	}
	s := New(nil, core, "127.0.0.1:0", reg, nil).WithConversationHistory(history, "owner")
	ingestHistory(t, s, history, 1)
	row, err := cat.FindBinding(t.Context(), sessioncatalog.Binding{OwnerID: "owner", Platform: "opencode", SourceKey: "source", NativeID: "native"})
	if err != nil {
		t.Fatal(err)
	}
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	if _, err := core.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,0),(?,1,?,'opencode',0,NULL)`, root, root, root, row.ID); err != nil {
		t.Fatal(err)
	}
	svc := sessionMCPService{server: s}
	rows, err := svc.ListSessions(t.Context(), "")
	if err != nil || len(rows) != 1 || rows[0].ID != root {
		t.Fatal(rows, err)
	}
	d, err := svc.GetSession(t.Context(), rows[0].Platform, rows[0].ID, 10)
	if err != nil || d.Session.ID != root {
		t.Fatalf("list-to-get: %v %v", d, err)
	}
	if _, err := svc.GetSession(t.Context(), "r-other:opencode", root, 10); err == nil {
		t.Fatal("wrong owner admitted")
	}
}

func TestMCPHandoffListToSend(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const binding = "ocm_00000000-0000-4000-8000-000000000002"
	reg.Register(&fakePlatform{PlatformID: "old", SessionList: []db.Session{{ID: root}}})
	reg.Register(&fakePlatform{PlatformID: "test", SessionList: []db.Session{{ID: binding}}})
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	svc := sessionMCPService{server: s}
	rows, err := svc.ListSessions(t.Context(), "")
	if err != nil || len(rows) != 1 || rows[0].ID != root || rows[0].Platform != "test" {
		t.Fatalf("unexpected rows: %+v %v", rows, err)
	}
	_, route, id, public, release, err := svc.activeBinding(t.Context(), rows[0].Platform, rows[0].ID)
	defer release()
	if err != nil || route != "test" || id != binding || public != root {
		t.Fatal(route, id, public, err)
	}
}

func TestSwitchedConversationRoutesStableID(t *testing.T) {
	s, binding := canonicalHTTPFixture(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	_, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,pending) VALUES(?,0,?,'old',0,1,''),(?,1,?,'test',0,NULL,'history')`, root, root, root, binding)
	if err != nil {
		t.Fatal(err)
	}
	handler := s.withOwnedSessionPath(func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") != binding || r.URL.Query().Get("platform") != "test" || sessionhandoff.Current(r.Context()).Pending != "history" || w.Header().Get("X-Ocman-Session-ID") != root {
			t.Fatalf("wrong binding: %s %s %v", r.PathValue("id"), r.URL, w.Header())
		}
		w.WriteHeader(http.StatusNoContent)
	})
	request := func(method, platform string, want int, id ...string) {
		t.Helper()
		target := root
		if len(id) > 0 {
			target = id[0]
		}
		r := httptest.NewRequest(method, "/api/session/"+target+"?platform="+platform, nil)
		r.SetPathValue("id", target)
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
	}
	request(http.MethodGet, "old", http.StatusNoContent)
	request(http.MethodGet, "r-missing:old", http.StatusServiceUnavailable)
	request(http.MethodPost, "old", http.StatusConflict)
	request(http.MethodPost, "test", http.StatusNoContent)
	// A stale link to an execution reads the conversation it belongs to.
	request(http.MethodGet, "test", http.StatusNoContent, binding)
	request(http.MethodPost, "test", http.StatusConflict, binding)
	release, ok := s.handoffModule().Lock(root)
	if !ok {
		t.Fatal("lock not released")
	}
	defer release()
	request(http.MethodPost, "test", http.StatusConflict)
}

func TestSwitchedEventsAndPins(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	root, binding := "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	p := &compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "test"}, rows: []db.Session{{ID: root, Platform: "old"}, {ID: binding, Platform: "test"}}}
	reg.Register(p)
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	if err := s.stateDB.PinSession(t.Context(), "old", root); err != nil {
		t.Fatal(err)
	}
	rows, err := s.sidebarSessionRows(t.Context(), platforms.SidebarQuery{Sticky: true, Limit: 1}, true)
	if err != nil || len(rows) != 1 || !rows[0].Pinned || p.query.Limit < 2 {
		t.Errorf("pin or page lost: %v %v %d", len(rows), err, p.query.Limit)
	}
	for _, event := range []string{"ocman.session.changed", "ocman.queue.updated"} {
		if _, ok := s.publicSessionEvent(event, []byte(`{"sessionID":"`+root+`","session":{"id":"`+root+`"}}`)); ok {
			t.Errorf("retired %s published", event)
		}
		if data, ok := s.publicSessionEvent(event, []byte(`{"sessionID":"`+binding+`"}`)); !ok || !strings.Contains(string(data), root) {
			t.Errorf("unprojected %s: %s", event, data)
		}
	}
}

func TestSwitchedConversationSendCarriesContextOnce(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const binding = "ocm_00000000-0000-4000-8000-000000000002"
	var sent []string
	reg.Register(&fakePlatform{PlatformID: "test", SessionFn: func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo"}}, nil
	}, SendMessageFn: func(req platforms.SendMessageRequest) error { sent = append(sent, req.Message); return nil }})
	if _, err := srv.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count,pending) VALUES(?,0,?,'old',0,1,''),(?,1,?,'test',0,NULL,'history ')`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	send := func(message string) error {
		a, err := srv.handoffModule().Active(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		return srv.sendNow(sessionhandoff.WithSegment(t.Context(), a), "test", platforms.SendMessageRequest{SessionID: binding, Message: message})
	}
	_ = send(" ")
	if a, _ := srv.handoffModule().Active(t.Context(), root); a.Pending != "history " {
		t.Fatalf("blank send consumed context: %+v", a)
	}
	for _, message := range []string{"first", "second"} {
		if err := send(message); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(sent); n < 2 || sent[n-2] != "history first" || sent[n-1] != "second" {
		t.Fatalf("sent = %q", sent)
	}

	// A stream keeps serving only while its execution is the active one.
	a, _ := srv.handoffModule().Active(t.Context(), root)
	if !srv.streamExecutionCurrent(t.Context()) || !srv.streamExecutionCurrent(sessionhandoff.WithSegment(t.Context(), a)) {
		t.Fatal("active execution reported retired")
	}
	if srv.streamExecutionCurrent(sessionhandoff.WithSegment(t.Context(), sessionhandoff.Segment{Root: root, Binding: root})) {
		t.Fatal("retired execution reported current")
	}
}

type retainedTestPrices struct{}

func (retainedTestPrices) CalcCost(model string, input, _, _, _ int64) float64 {
	if model == "test-model" {
		return float64(input)
	}
	return 0
}

// A segment whose platform was disabled still reads from state_conv.db.
func TestRetainedSegmentReadsStoredHistory(t *testing.T) {
	core := statetest.Open(t, ModuleSchemas()...)
	cat, err := sessioncatalog.New(core)
	if err != nil {
		t.Fatal(err)
	}
	native := &canonicalMetadataNative{fakePlatform: &fakePlatform{PlatformID: "opencode", SessionList: []db.Session{{ID: "native", Directory: "/repo"}}}}
	history := statev2test.Open(t)
	adapter, err := owned.New(t.Context(), native, cat, history, "owner")
	if err != nil {
		t.Fatal(err)
	}
	reg := platforms.NewRegistry()
	reg.Register(adapter)
	if err := reg.EnableCanonicalSessions(); err != nil {
		t.Fatal(err)
	}
	s := New(nil, core, "127.0.0.1:0", reg, nil).WithConversationHistory(history, "owner").WithHistoryPricing(retainedTestPrices{})
	ingestHistory(t, s, history, 1)
	row, err := cat.FindBinding(t.Context(), sessioncatalog.Binding{OwnerID: "owner", Platform: "opencode", SourceKey: "source", NativeID: "native"})
	if err != nil {
		t.Fatal(err)
	}
	instance, err := history.FindInstance(t.Context(), "owner", "opencode", "source")
	if err != nil {
		t.Fatal(err)
	}
	key := statev2.Key{InstanceID: instance.ID, SessionID: row.ID}
	before, err := history.ReadConversation(t.Context(), key, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := history.Commit(t.Context(), statev2.Batch{
		ExpectedRevision: before.Session.Revision,
		Session:          statev2.Session{Key: statev2.Key{InstanceID: instance.ID, SessionID: row.ID}, Directory: "/repo", ReadFormat: statev2.ConversationReadFormat},
		Messages:         []statev2.Message{{ID: "priced", Role: "assistant", Model: "test-model", TokensInput: 2, ConversationVisible: true, Extensions: []byte(`{"role":"assistant","modelID":"test-model","tokens":{"input":2}}`)}},
	}); err != nil {
		t.Fatal(err)
	}
	if s.handoffModule().Retained == nil {
		t.Fatal("retained history not wired")
	}
	d, err := s.retainedSegment(t.Context(), "cnx_disabled", row.ID, 10, 0)
	if err != nil || d.Session.ID != row.ID || d.Session.Platform != "cnx_disabled" || d.ConversationSource != "statev2" {
		t.Fatalf("retained read: %+v %v", d, err)
	}
	retained, err := owned.NewRetained(cat, history, "owner", platforms.HistoryIdentity{Platform: "opencode", SourceKey: "source"}, retainedTestPrices{})
	if err != nil {
		t.Fatal(err)
	}
	fallback, err := s.retainedSegmentSummary(t.Context(), "cnx_disabled", row.ID)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := retained.StoredSessionSummary(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, totals := range []*db.Session{d.Session, fallback, registered} {
		if totals.TotalCost != 0 || totals.TotalEstCost != 2 || totals.TotalEffectiveCost != 2 {
			t.Fatalf("retained costs: %+v", totals)
		}
	}
	if _, err := s.retainedSegment(t.Context(), "cnx_disabled", "ocm_00000000-0000-4000-8000-000000000009", 10, 0); err == nil {
		t.Fatal("unknown session read")
	}
	s.historyOwner = "other"
	if _, err := s.retainedSegment(t.Context(), "cnx_disabled", row.ID, 10, 0); err == nil {
		t.Fatal("another owner's history read")
	}
}

// Seen, archive and snooze follow the conversation across switches: they are
// stored under its original platform and public ID, like pins.
func TestSwitchedConversationStateFlags(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	root, binding := "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	p := &compactTestPlatform{fakePlatform: &fakePlatform{PlatformID: "test"}, rows: []db.Session{{ID: root, Platform: "old", TimeUpdated: 1}, {ID: binding, Platform: "test", TimeUpdated: 1}}}
	reg.Register(p)
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	sub, unsubscribe := s.broadcastHub.subscribe()
	defer unsubscribe()
	events := func() string {
		var got []string
		for {
			select {
			case ev := <-sub.ch:
				if strings.Contains(string(ev.data), root) {
					got = append(got, ev.event+" "+string(ev.data))
				}
			case <-time.After(50 * time.Millisecond):
				return strings.Join(got, "\n")
			}
		}
	}
	post := func(handler http.HandlerFunc, body string) {
		t.Helper()
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest(http.MethodPost, "/api/session/snooze", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
		}
	}
	post(s.handleSeenSession, `{"platform":"test","sessionId":"`+root+`","timeUpdated":1}`)
	if got := events(); !strings.Contains(got, "ocman.session.seen") {
		t.Errorf("seen event lost: %s", got)
	}
	rows, err := s.sidebarSessionRows(t.Context(), platforms.SidebarQuery{Limit: 10}, true)
	if err != nil || len(rows) != 1 || !rows[0].Seen {
		t.Fatalf("seen lost: %+v %v", rows, err)
	}
	mux := http.NewServeMux()
	s.snoozeModule().Routes(moduleRouter{s: s, mux: mux})
	until := time.Now().Add(time.Hour).UnixMilli()
	post(mux.ServeHTTP, fmt.Sprintf(`{"platform":"test","sessionId":"%s","until":%d}`, root, until))
	if got := events(); !strings.Contains(got, fmt.Sprint(until)) {
		t.Errorf("snooze event lost: %s", got)
	}
	rows, err = s.sidebarSessionRows(t.Context(), platforms.SidebarQuery{Limit: 10}, true)
	if err != nil || len(rows) != 1 || rows[0].SnoozedUntil != until {
		t.Fatalf("snooze lost: %+v %v", rows, err)
	}
	post(s.handleArchiveSession, `{"platform":"test","sessionId":"`+root+`","timeUpdated":1,"archived":true}`)
	if got := events(); !strings.Contains(got, `"archived":true`) {
		t.Errorf("archive event lost: %s", got)
	}
	rows, err = s.sidebarSessionRows(t.Context(), platforms.SidebarQuery{Limit: 10}, true)
	if err != nil || len(rows) != 1 || !rows[0].Archived || rows[0].SnoozedUntil != 0 {
		t.Fatalf("archive lost: %+v %v", rows, err)
	}
	archived, err := s.stateDB.ArchivedSessions(t.Context())
	if _, ok := archived[state.Key{Platform: "old", SessionID: root}]; err != nil || !ok {
		t.Fatalf("archive key: %v %v", archived, err)
	}
	// Full session lists overlay state after projection.
	list := []db.Session{{ID: root, Platform: "test", TimeUpdated: 1}}
	if err := s.applySessionState(t.Context(), list); err != nil || !list[0].Archived || list[0].SeenTimeUpdated != 1 {
		t.Fatalf("list state: %+v %v", list[0], err)
	}
	single := db.Session{ID: root, Platform: "test", TimeUpdated: 1}
	if err := s.applySingleSessionState(t.Context(), &single); err != nil || !single.Archived {
		t.Fatalf("single state: %+v %v", single, err)
	}
}

// Regression: the sidebar sends a switched conversation as (active connection,
// public ID). The connection never owned the public ID, so state writes 404'd.
func TestSwitchedToConnectionStateWrites(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	eventConnection(t, reg, "cnx_work", "local", "work")
	binding := eventCatalogueRow(t, s, "local", "work")
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'opencode',0,1),(?,1,?,'cnx_work',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.snoozeModule().Routes(moduleRouter{s: s, mux: mux})
	until := time.Now().Add(time.Hour).UnixMilli()
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		body    string
	}{
		{"seen", s.handleSeenSession, `{"platform":"cnx_work","sessionId":"` + root + `","timeUpdated":1}`},
		{"snooze", mux.ServeHTTP, fmt.Sprintf(`{"platform":"cnx_work","sessionId":"%s","until":%d}`, root, until)},
		{"archive", s.handleArchiveSession, `{"platform":"cnx_work","sessionId":"` + root + `","timeUpdated":1,"archived":true}`},
	} {
		w := httptest.NewRecorder()
		tc.handler(w, httptest.NewRequest(http.MethodPost, "/api/session/snooze", strings.NewReader(tc.body)))
		if w.Code != http.StatusOK {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	snoozed, err := s.stateDB.SnoozedSessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Archive supersedes snooze, so only the archive remains under the durable key.
	archived, err := s.stateDB.ArchivedSessions(t.Context())
	if _, ok := archived[state.Key{Platform: "opencode", SessionID: root}]; err != nil || !ok || len(snoozed) != 0 {
		t.Fatalf("archived %v snoozed %v %v", archived, snoozed, err)
	}
}

// Regression: a PR watch created before a switch names the conversation by its
// original platform. Its notices must reach the active execution, not wake the
// retired one, whose output the conversation no longer shows.
func TestBackgroundDeliveryReachesActiveBinding(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	root, binding := "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	reg.Register(&fakePlatform{PlatformID: "old", SessionList: []db.Session{{ID: root}}})
	reg.Register(&fakePlatform{PlatformID: "test", SessionList: []db.Session{{ID: binding}}})
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	if err := s.enqueueConversation(t.Context(), "old", true, platforms.SendMessageRequest{SessionID: root, Message: "PR update"}); err != nil {
		t.Fatal(err)
	}
	retired, _ := s.stateDB.CountQueuedMessages(t.Context(), "old", root)
	active, _ := s.stateDB.CountQueuedMessages(t.Context(), "test", binding)
	if retired != 0 || active != 1 {
		t.Fatalf("queued retired=%d active=%d", retired, active)
	}
	// Another machine's platform never resolves to this conversation.
	if err := s.enqueueConversation(t.Context(), "r-other:old", true, platforms.SendMessageRequest{SessionID: root, Message: "x"}); err == nil {
		t.Fatal("other owner admitted")
	}
	release, _ := s.handoffModule().Lock(root)
	defer release()
	if err := s.enqueueConversation(t.Context(), "old", true, platforms.SendMessageRequest{SessionID: root, Message: "x"}); err == nil {
		t.Fatal("delivery raced a switch")
	}
}

// Nothing reaches an execution the conversation switched away from: a stale
// queued message or direct caller is refused at dispatch.
func TestSendToRetiredExecutionIsRefused(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	root, binding := "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	reg.Register(&fakePlatform{PlatformID: "old", SessionList: []db.Session{{ID: root}}})
	reg.Register(&fakePlatform{PlatformID: "test", SessionList: []db.Session{{ID: binding}}})
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	if err := s.sendNow(t.Context(), "old", platforms.SendMessageRequest{SessionID: root, Message: "late"}); !errors.Is(err, sessionhandoff.ErrRetired) {
		t.Fatalf("retired execution reached: %v", err)
	}
	if err := s.sendNow(t.Context(), "test", platforms.SendMessageRequest{SessionID: binding, Message: "now"}); errors.Is(err, sessionhandoff.ErrRetired) {
		t.Fatalf("active execution refused: %v", err)
	}
}

// PR links belong to the conversation: a link made before a switch stays under
// the conversation's Ocman ID, and is shown, counted and delivered on the
// platform the conversation is active on now.
func TestPRLinksFollowTheConversation(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	root, binding := "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	reg.Register(&fakePlatform{PlatformID: "old", SessionList: []db.Session{{ID: root}}})
	reg.Register(&fakePlatform{PlatformID: "test", SessionList: []db.Session{{ID: binding}}})
	payload := fmt.Sprintf(`{"platform":"old","sessionId":%q,"directory":"/repo","remoteId":"local","remote":{"host":"forge","repo":"o/r"},"number":7,"watching":true}`, root)
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_pull_request VALUES(?,'forge','o/r',7,?)`, root, payload); err != nil {
		t.Fatal(err)
	}
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	var key, stored string
	if err := s.stateDB.SQL().QueryRow(`SELECT session_id, payload FROM session_pull_request`).Scan(&key, &stored); err != nil || key != root || stored != payload {
		t.Fatalf("link changed: %s %s %v", key, stored, err)
	}
	counts, err := s.prWorkflowModule().BackgroundCounts(t.Context())
	if err != nil || len(counts) != 1 || counts[state.Key{Platform: "test", SessionID: root}] != 1 {
		t.Fatalf("watch counts = %v %v", counts, err)
	}
	for platform, want := range map[string]int{"test": 1, "old": 0} {
		links, err := s.prWorkflowModule().LinkedSessions(t.Context(), platform, "forge", "o/r")
		if err != nil || len(links) != want || (want == 1 && (links[0].SessionID != root || links[0].Platform != "test")) {
			t.Fatalf("linked sessions on %s = %+v %v", platform, links, err)
		}
	}
	route, err := s.prWatchRoute(t.Context(), "old", root)
	if err != nil || route != "test" {
		t.Fatalf("watch route %q %v", route, err)
	}
}

func TestPRTargetNamesTheConversation(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	root, binding := "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	reg.Register(&fakePlatform{PlatformID: "old", SessionList: []db.Session{{ID: root, Directory: "/repo"}}})
	reg.Register(&fakePlatform{PlatformID: "test", SessionList: []db.Session{{ID: binding, Directory: "/repo"}}, SessionFn: func(id string) (*platforms.SessionDetail, error) {
		if id != binding {
			return nil, platforms.ErrNotFound
		}
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo"}}, nil
	}})
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ id, platform string }{{root, "test"}, {root, "old"}, {binding, "test"}} {
		w := httptest.NewRecorder()
		target, ok := s.prTarget(w, httptest.NewRequest(http.MethodGet, "/?platform="+tc.platform, nil), tc.id)
		if !ok || target.SessionID != root || target.Platform != "test" || target.Directory != "/repo" {
			t.Errorf("%s on %s: %+v %d %s", tc.id, tc.platform, target, w.Code, w.Body.String())
		}
	}
}

func TestConversationStateRefusals(t *testing.T) {
	s, reg := newSessionsTestServer(t)
	root, binding := "ocm_00000000-0000-4000-8000-000000000001", "ocm_00000000-0000-4000-8000-000000000002"
	reg.Register(&fakePlatform{PlatformID: "old", SessionList: []db.Session{{ID: root}}})
	reg.Register(&fakePlatform{PlatformID: "test", SessionList: []db.Session{{ID: binding}}})
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'test',0,NULL)`, root, root, root, binding); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.snoozeModule().Routes(moduleRouter{s: s, mux: mux})
	until := time.Now().Add(time.Hour).UnixMilli()
	for _, tc := range []struct {
		name, body string
		handler    http.HandlerFunc
		want       int
	}{
		{"snooze names an execution", fmt.Sprintf(`{"platform":"test","sessionId":%q,"until":%d}`, binding, until), mux.ServeHTTP, http.StatusNotFound},
		{"pin from a disconnected machine", `{"platform":"r-gone:test","sessionId":"` + root + `","pinned":true}`, s.handlePinSession, http.StatusServiceUnavailable},
	} {
		w := httptest.NewRecorder()
		tc.handler(w, httptest.NewRequest(http.MethodPost, "/api/session/snooze", strings.NewReader(tc.body)))
		if w.Code != tc.want {
			t.Errorf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}
	reg.Register(&fakePlatform{PlatformID: "r-box:test"})
	if err := s.checkConversationOwner("r-box:test", "test"); !errors.Is(err, platforms.ErrNotFound) {
		t.Errorf("other machine admitted: %v", err)
	}
	// Without stored history an earlier segment cannot be read from it.
	if _, err := s.retainedSegment(t.Context(), "old", root, 1, 0); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Errorf("retained read without history: %v", err)
	}
	// Snooze events that are not JSON pass through untouched.
	s.broadcastSnooze("ocman.session.changed", []byte("not json"))
}
