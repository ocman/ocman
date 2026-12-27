package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/prworkflow"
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
	life.ReadOnly = false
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

func TestPRMachinesIncludeDisconnectedRemotes(t *testing.T) {
	s := testServer(t)
	s.registry.Register(&fakePlatform{PlatformID: "r-box:fake"})
	for i, name := range []string{"Box", "", "Disabled"} {
		id, err := s.stateDB.AddRemote(t.Context(), "host:"+string(rune('1'+i)), "token", name)
		if err != nil {
			t.Fatal(err)
		}
		switch name {
		case "Box":
			err = s.stateDB.SetRemoteHealth(t.Context(), id, "box", "ok", "", 1, 1)
		case "Disabled":
			err = s.stateDB.UpdateRemoteConfig(t.Context(), id, name, "host:3", false, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.prMachines(t.Context())
	if err != nil || len(got) != 2 {
		t.Fatalf("machines=%+v err=%v", got, err)
	}
	byName := map[string]prworkflow.Machine{got[0].Name: got[0], got[1].Name: got[1]}
	if box := byName["Box"]; box.ID != "box" || len(box.Platforms) != 1 || box.Platforms[0] != "r-box:fake" {
		t.Fatalf("connected: %+v", got)
	}
	if off, ok := byName["host:2"]; !ok || len(off.Platforms) != 0 {
		t.Fatalf("never connected: %+v", got)
	}
}

func TestPRMachinesWithoutState(t *testing.T) {
	if got, err := (&Server{}).prMachines(t.Context()); got != nil || err != nil {
		t.Fatal(got, err)
	}
	s := testServer(t)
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
	if got := s.prSessionTitle(t.Context(), "fake", "gone"); got != "" {
		t.Fatalf("missing session title=%q", got)
	}
}
