package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

// The model picker is answered from the cache, while cooldowns stay live and a
// favorite change makes the next read ask the platform again.
func TestSessionModelsServedFromCache(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	var reads atomic.Int32
	reg.Register(&fakePlatform{
		PlatformID:  "opencode",
		SessionList: []db.Session{mkSession("opencode", "s1", "t", 1)},
		SessionModelsFn: func() *platforms.SessionModelsResponse {
			reads.Add(1)
			return &platforms.SessionModelsResponse{Models: []platforms.SessionModel{{Provider: "a", Model: "x"}}}
		},
	})
	read := func() platforms.SessionModelsResponse {
		t.Helper()
		rr := httptest.NewRecorder()
		serveSessionRoute(srv.handleSessionModels, rr, httptest.NewRequest(http.MethodGet, "/api/session/s1/models", nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("GET models = %d: %s", rr.Code, rr.Body.String())
		}
		var body platforms.SessionModelsResponse
		mustUnmarshal(t, rr.Body.Bytes(), &body)
		return body
	}

	read()
	srv.sessions.RecordCooldown(t.Context(), "a", time.Hour)
	if body := read(); body.Models[0].CooldownUntil == nil {
		t.Fatal("cached list lost the live cooldown")
	}
	if n := reads.Load(); n != 1 {
		t.Fatalf("platform reads = %d, want 1 (second answered from cache)", n)
	}

	rec := httptest.NewRecorder()
	body := `{"platform":"opencode","provider":"a","model":"x"}`
	serveModule(srv, srv.favoritesModule(), rec, httptest.NewRequest(http.MethodPost, "/api/favorites", strings.NewReader(body)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST favorite = %d: %s", rec.Code, rec.Body.String())
	}
	read()
	if n := reads.Load(); n != 2 {
		t.Fatalf("platform reads after favorite = %d, want 2", n)
	}
}

func TestSessionModelsEventNamesTheSession(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()
	srv.broadcastSessionModelsChanged("opencode", "s1")
	select {
	case ev := <-sub.ch:
		if ev.event != "ocman.session.models" || string(ev.data) != `{"platform":"opencode","sessionID":"s1"}` {
			t.Fatalf("event = %s %s", ev.event, ev.data)
		}
	case <-time.After(time.Second):
		t.Fatal("no event published")
	}
}

// A switched conversation's models are read through its execution binding;
// the browser knows only the conversation, so the event must name it.
func TestSessionModelsEventUsesConversationID(t *testing.T) {
	f := newSwitchSendFixture(t)
	if w := f.post(`{"message":"continue here","switchTo":"test"}`); w.Code != http.StatusNoContent {
		t.Fatalf("switch: %d %s", w.Code, w.Body.String())
	}
	data, _ := json.Marshal(map[string]string{"platform": "test", "sessionID": sendSwitchDest})
	got, ok := f.s.publicSessionEvent("ocman.session.models", data)
	var fields map[string]string
	if !ok || json.Unmarshal(got, &fields) != nil || fields["sessionID"] != sendSwitchRoot {
		t.Fatalf("binding event = %s (published %v), want conversation %s", got, ok, sendSwitchRoot)
	}
	retired, _ := json.Marshal(map[string]string{"platform": "old", "sessionID": sendSwitchRoot})
	if got, ok := f.s.publicSessionEvent("ocman.session.models", retired); ok {
		t.Fatalf("retired execution's event published: %s", got)
	}
}

// ?refresh=1 (after /reload or /restart) reads the platform even when the
// cached list is fresh, and caches the new list.
func TestSessionModelsRefreshBypassesCache(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	var reads atomic.Int32
	reg.Register(&fakePlatform{
		PlatformID:  "opencode",
		SessionList: []db.Session{mkSession("opencode", "s1", "t", 1)},
		SessionModelsFn: func() *platforms.SessionModelsResponse {
			n := reads.Add(1)
			return &platforms.SessionModelsResponse{Models: []platforms.SessionModel{{Provider: "a", Model: fmt.Sprint("m", n)}}}
		},
	})
	read := func(target string) string {
		t.Helper()
		rr := httptest.NewRecorder()
		serveSessionRoute(srv.handleSessionModels, rr, httptest.NewRequest(http.MethodGet, target, nil))
		var body platforms.SessionModelsResponse
		mustUnmarshal(t, rr.Body.Bytes(), &body)
		return body.Models[0].Model
	}
	first := read("/api/session/s1/models")
	if got := read("/api/session/s1/models?refresh=1"); got == first {
		t.Fatalf("refresh returned the cached list %q", got)
	}
	refreshed := read("/api/session/s1/models")
	if refreshed == first || reads.Load() != 2 {
		t.Fatalf("after refresh: %q with %d platform reads, want the refreshed list from cache", refreshed, reads.Load())
	}
}
