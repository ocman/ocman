package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/share"
	"github.com/ocman/ocman/internal/testutil"
)

type remoteShareHistory struct {
	*fakePlatform
	completed, refreshed atomic.Bool
}

func (*remoteShareHistory) MarkSessionDirty(string) {}

func (p *remoteShareHistory) RefreshSession(context.Context, string) error {
	p.refreshed.Store(p.completed.Load())
	return nil
}

func TestRemoteCompletedTurnReachesExistingShare(t *testing.T) {
	owner, hub, _ := ownerWatchEventFixture(t)
	history := &remoteShareHistory{fakePlatform: &fakePlatform{PlatformID: "fake"}}
	history.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		d := &platforms.SessionDetail{Session: &db.Session{ID: id}, Messages: []db.Message{
			{ID: "m1", SessionID: id, TimeCreated: 1, Data: json.RawMessage(`{"role":"user"}`)},
		}}
		if history.refreshed.Load() {
			d.Messages = append(d.Messages, db.Message{ID: "m2", SessionID: id, TimeCreated: 2, Data: json.RawMessage(`{"role":"assistant","finish":"stop"}`)})
			d.Parts = []db.Part{{ID: "p2", SessionID: id, MessageID: "m2", Data: json.RawMessage(`{"type":"text","text":"final answer"}`)}}
		}
		return d, nil
	}
	owner.registry.Register(history)
	relay := newTestRelay(t)
	hub.WithRelay(relay.URL, "flag")
	w := httptest.NewRecorder()
	serveRoutes(t, hub, w, httptest.NewRequest(http.MethodPost, "/api/session/s1/share?platform=r-machine:fake", nil))
	if w.Code != http.StatusCreated {
		t.Fatalf("share creation status: %d %s", w.Code, w.Body)
	}
	var view sharedLink
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	link, err := url.Parse(view.URL)
	if err != nil {
		t.Fatal(err)
	}
	key, err := share.ParseKey(strings.TrimPrefix(link.Fragment, "k="))
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(link.Path, "/v/")
	if chunks := readRelayChunks(t, relay.URL, id, key); len(chunks) != 1 {
		t.Fatalf("wanted one initial chunk, got %d", len(chunks))
	}
	history.completed.Store(true)
	sink := owner.sessionEventSink()
	sink.OnSessionStatus("fake", "s1", db.StatusDone, 0)
	sink.OnSessionIdle("fake", "s1")
	testutil.WaitFor(t, time.Second, "completed reply in the existing share", func() bool {
		messages, parts := mergeChunks(readRelayChunks(t, relay.URL, id, key))
		return messages["m2"] && parts["p2"]
	})
}
