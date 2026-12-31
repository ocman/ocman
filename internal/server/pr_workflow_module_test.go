package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/prworkflow"
	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/statev2"
)

type prLifecyclePlatform struct {
	*fakePlatform
	life *platforms.SessionLifecycle
	err  error
}

func (p prLifecyclePlatform) SessionLifecycle(context.Context, string) (*platforms.SessionLifecycle, error) {
	return p.life, p.err
}

func TestPRTargetAndOwnership(t *testing.T) {
	s := testServer(t)
	p := &fakePlatform{PlatformID: "fake", SessionFn: func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo"}}, nil
	}}
	s.registry.Register(p)
	req := httptest.NewRequest(http.MethodGet, "/api/session/s1/pull-requests?platform=fake", nil)
	target, ok := s.prTarget(httptest.NewRecorder(), req, "s1")
	if !ok || target.RemoteID != "local" || target.Directory != "/repo" {
		t.Fatal(target, ok)
	}
	if _, err := s.prOwner(t.Context(), prworkflow.Target{Platform: "fake", RemoteID: "other"}); err == nil {
		t.Fatal("mismatch accepted")
	}
	if _, err := s.prOwner(t.Context(), prworkflow.Target{Platform: "r-box:fake", RemoteID: "other"}); err == nil {
		t.Fatal("mismatch accepted")
	}
	if _, err := s.prOwner(t.Context(), prworkflow.Target{Platform: "r-box:fake", RemoteID: "box"}); err == nil {
		t.Fatal("disconnected owner accepted")
	}
	remoteReq := httptest.NewRequest(http.MethodGet, "/api/session/s1/pull-requests?platform=r-box:fake", nil)
	w := httptest.NewRecorder()
	if _, ok := s.prTarget(w, remoteReq, "s1"); ok || w.Code != 503 {
		t.Fatal(w.Code)
	}
	p.SessionFn = func(string) (*platforms.SessionDetail, error) { return nil, errors.New("missing") }
	if _, ok := s.prTarget(httptest.NewRecorder(), req, "s1"); ok {
		t.Fatal("missing session accepted")
	}
	if _, ok := s.prTarget(httptest.NewRecorder(), req, "bad/id"); ok {
		t.Fatal("invalid ID accepted")
	}
	if s.prWorkflowModule().Name() != "pr-workflow" {
		t.Fatal("missing module")
	}
}

func TestPRWatchAdmission(t *testing.T) {
	s := testServer(t)
	target := prworkflow.Target{Platform: "fake", SessionID: "s1", RemoteID: "local"}
	if s.prWatchReady(t.Context(), target) {
		t.Fatal("missing platform admitted")
	}
	p := &fakePlatform{PlatformID: "fake"}
	s.registry.Register(p)
	if s.prWatchReady(t.Context(), target) {
		t.Fatal("missing lifecycle admitted")
	}
	life := &platforms.SessionLifecycle{Status: db.SessionStatus("done")}
	adapter := prLifecyclePlatform{fakePlatform: p, life: life}
	s.registry.Register(adapter)
	if !s.prWatchReady(t.Context(), target) {
		t.Fatal("idle session not admitted")
	}
	for _, status := range []db.SessionStatus{db.StatusWaiting, db.StatusDone, db.StatusError, db.StatusInterrupted} {
		life.Status = status
		if !s.prWatchReady(t.Context(), target) {
			t.Fatalf("settled session %q not admitted", status)
		}
	}
	for _, status := range []db.SessionStatus{db.StatusBusy, db.StatusLimited} {
		life.Status = status
		if s.prWatchReady(t.Context(), target) {
			t.Fatal(status)
		}
	}
	life.Status = db.StatusWaiting
	adapter.err = errors.New("lifecycle unavailable")
	s.registry.Register(adapter)
	if s.prWatchReady(t.Context(), target) {
		t.Fatal("unavailable lifecycle admitted")
	}
	adapter.err = nil
	adapter.life = nil
	s.registry.Register(adapter)
	if s.prWatchReady(t.Context(), target) {
		t.Fatal("nil lifecycle admitted")
	}
	adapter.life = life
	s.registry.Register(adapter)
	life.ReadOnly = true
	if s.prWatchReady(t.Context(), target) {
		t.Fatal("read-only admitted")
	}
	life.ReadOnly, life.External = false, true
	if s.prWatchReady(t.Context(), target) {
		t.Fatal("a watch would continue a session the user did not")
	}
	life.External = false
	if err := s.stateDB.ArchiveSession(t.Context(), "fake", "s1", 0); err != nil {
		t.Fatal(err)
	}
	if !s.prWatchReady(t.Context(), target) {
		t.Fatal("archived waiting session did not admit its PR watch notice")
	}
	life.Status = db.StatusBusy
	if s.prWatchReady(t.Context(), target) {
		t.Fatal("archived busy session admitted a PR watch notice")
	}
}

func TestPRMetadataEventCarriesNoIdentifiers(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()
	srv.broadcastPRMetadataUpdated()
	select {
	case ev := <-sub.ch:
		if ev.event != "ocman.pr.metadata" || string(ev.data) != `{}` {
			t.Fatalf("the global stream is not loopback-only, so the event must carry nothing, got %s %s", ev.event, ev.data)
		}
	case <-time.After(time.Second):
		t.Fatal("no event published")
	}
}

func TestPRMachinesFollowThePublishedConnection(t *testing.T) {
	served := map[string][]string{"box": {"r-box:fake"}}
	// Both rows know the same instance ID, but only the clone is published.
	remotes := []state.Remote{
		{LocalID: 1, RemoteID: "box", DisplayName: "Original", Enabled: true},
		{LocalID: 2, DisplayName: "Clone", Enabled: true},
		{LocalID: 3, Address: "host:3", Enabled: true},
		{LocalID: 4, DisplayName: "Disabled"},
		{LocalID: 5, RemoteID: "gone", DisplayName: "Accepted", Enabled: true},
		{LocalID: 6, RemoteID: "gone", DisplayName: "Refused", LastHealth: "duplicate-identity", Enabled: true},
	}
	got := publishedPRMachines(remotes, served, func(id int64) (hostsvc.Host, string, bool) { return nil, "box", id == 2 })
	want := []prworkflow.Machine{
		{ID: "box", Name: "Original", AgentName: "Original"},
		{ID: "box", Name: "Clone", Platforms: served["box"], AgentName: "Clone"},
		// Agents never see an address.
		{Name: "host:3", AgentName: "Remote 3"},
		// A refused clone stays unaddressable while the accepted one is offline.
		{ID: "gone", Name: "Accepted", AgentName: "Accepted"},
		{Name: "Refused", AgentName: "Refused"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("machines=%+v want %+v", got, want)
	}
}

func TestPRMachinesReadsConfiguredRemotes(t *testing.T) {
	s := testServer(t)
	s.registry.Register(&fakePlatform{PlatformID: "r-box:fake"})
	s.SetRemoteManager(remote.NewManager(s.registry, s.router(), s.stateDB, ""))
	if _, err := s.stateDB.AddRemote(t.Context(), "host:1", "token", "Box"); err != nil {
		t.Fatal(err)
	}
	if got, err := s.prMachines(t.Context()); err != nil || len(got) != 1 || got[0].Name != "Box" || got[0].Platforms != nil {
		t.Fatalf("machines=%+v err=%v", got, err)
	}
}

func TestCapabilitiesReportLocalAccess(t *testing.T) {
	s := testServer(t)
	for peer, want := range map[string]bool{"127.0.0.1:1": true, "192.0.2.1:1": false} {
		r := httptest.NewRequest(http.MethodGet, "/api/capabilities", nil)
		r.RemoteAddr = peer
		w := httptest.NewRecorder()
		s.handleCapabilities(w, r)
		var got struct{ LocalAccess *bool }
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.LocalAccess == nil || *got.LocalAccess != want {
			t.Fatalf("%s: localAccess=%v want %v (%v)", peer, got.LocalAccess, want, err)
		}
	}
}

func TestPRMachinesWithoutState(t *testing.T) {
	if got, err := (&Server{}).prMachines(t.Context()); got != nil || err != nil {
		t.Fatal(got, err)
	}
	s := testServer(t)
	s.SetRemoteManager(remote.NewManager(s.registry, s.router(), s.stateDB, ""))
	if err := s.stateDB.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.prMachines(t.Context()); err == nil {
		t.Fatal("unreadable remotes must be reported")
	}
}

func TestPRSessionTitle(t *testing.T) {
	s := testServer(t)
	p := &fakePlatform{PlatformID: "fake", SessionFn: func(id string) (*platforms.SessionDetail, error) {
		if id != "s1" {
			return nil, errors.New("missing")
		}
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Title: "Fix login"}}, nil
	}}
	s.registry.Register(p)
	if got := s.prSessionTitle(t.Context(), "fake", "s1"); got != "Fix login" {
		t.Fatalf("title=%q", got)
	}
	root := "ocm_00000000-0000-4000-8000-000000000001"
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,'s1','fake',0,NULL)`, root, root, root); err != nil {
		t.Fatal(err)
	}
	if got := s.prSessionTitle(t.Context(), "fake", root); got != "Fix login" {
		t.Fatalf("switched session title=%q", got)
	}
	if got := s.prSessionTitle(t.Context(), "fake", "gone"); got != "" {
		t.Fatalf("missing session title=%q", got)
	}
}

func TestPRSessionsCreated(t *testing.T) {
	if got, err := (&Server{}).prSessionsCreated(t.Context(), []string{"s1"}); err != nil || len(got) != 0 {
		t.Fatalf("without history: %v err=%v", got, err)
	}
	s := withReadyTestHistory(t, testServer(t))
	catalogue, err := sessioncatalog.New(s.stateDB)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	ids := map[string]string{}
	for native, created := range map[string]int64{"dated": started.UnixMilli(), "undated": 0} {
		// The catalogue of an older version kept the time of discovery, and
		// later metadata changes leave nothing to recognize it by.
		for _, title := range []string{"", "renamed"} {
			if _, err := catalogue.Reconcile(t.Context(), sessioncatalog.Source{OwnerID: "owner", Platform: "test", SourceKey: "fixture"},
				[]sessioncatalog.NativeSession{{ID: native, Title: title, Directory: "/repo", CreatedAt: started.AddDate(0, 0, 20).UnixMilli()}}); err != nil {
				t.Fatal(err)
			}
		}
		row, err := catalogue.FindBinding(t.Context(), sessioncatalog.Binding{OwnerID: "owner", Platform: "test", SourceKey: "fixture", NativeID: native})
		if err != nil {
			t.Fatal(err)
		}
		ids[native] = row.ID
		if _, err := s.historyAnalytics.Store.Commit(t.Context(), statev2.Batch{Session: statev2.Session{
			Key: statev2.Key{InstanceID: "fixture", SessionID: row.ID}, Directory: "/repo", CreatedAt: created, UpdatedAt: started.UnixMilli()}}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.prSessionsCreated(t.Context(), []string{ids["dated"], ids["undated"], "gone"})
	if err != nil || len(got) != 1 || !got[ids["dated"]].Equal(started) {
		t.Fatalf("created=%v err=%v", got, err)
	}
	if err := s.historyAnalytics.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.prSessionsCreated(t.Context(), []string{ids["dated"]}); err == nil {
		t.Fatal("unreadable history must be reported")
	}
}
