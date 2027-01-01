package server

import (
	"context"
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
	"github.com/ocman/ocman/internal/sessionmodels"
)

// The model picker is answered from the cache, while cooldowns stay live and a
// favorite change shows at once and makes the next read ask the platform again.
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
	// The star shows at once, before the background read it causes answers.
	if body := read(); !body.Models[0].IsFavorite {
		t.Fatal("cached list does not show the new favorite")
	}
	deadline := time.Now().Add(5 * time.Second)
	for reads.Load() != 2 {
		if time.Now().After(deadline) {
			t.Fatalf("platform reads after favorite = %d, want 2", reads.Load())
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSessionModelsEventNamesTheSession(t *testing.T) {
	srv := &Server{broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()
	srv.broadcastSessionModelsChanged(sessionmodels.Key{Platform: "opencode", SessionID: "s1", Directory: "/repo"})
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

// An ID the platform does not have must not get a list lent from another
// session, however it is addressed.
func TestSessionModelsRefusesUnknownSessionWithWarmCache(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	for _, id := range []platforms.ID{"opencode", "claudecode"} {
		reg.Register(&sessionCheckingPlatform{&fakePlatform{
			PlatformID:  string(id),
			SessionList: []db.Session{mkSession(string(id), string(id)+"-1", "t", 1)},
			SessionModelsFn: func() *platforms.SessionModelsResponse {
				return &platforms.SessionModelsResponse{HasProviders: true, Models: []platforms.SessionModel{{Provider: "a", Model: "x"}}}
			},
		}})
	}
	for _, tc := range []struct {
		target string
		want   int
	}{
		{"/api/session/opencode-1/models?platform=opencode", http.StatusOK},
		{"/api/session/missing/models?platform=opencode", http.StatusNotFound},
		{"/api/session/claudecode-1/models?platform=opencode", http.StatusNotFound},
	} {
		rr := httptest.NewRecorder()
		serveSessionRoute(srv.handleSessionModels, rr, httptest.NewRequest(http.MethodGet, tc.target, nil))
		if rr.Code != tc.want {
			t.Errorf("GET %s = %d, want %d: %s", tc.target, rr.Code, tc.want, rr.Body.String())
		}
	}
}

// A valid remote session can be missing from the hub's listing. Only its first
// read waits for the owner.
func TestSessionModelsReusesCacheForConfirmedUnlistedSession(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	p := &confirmingPlatform{}
	p.fakePlatform = &fakePlatform{PlatformID: "r-box:opencode", SessionModelsFn: func() *platforms.SessionModelsResponse {
		p.reads.Add(1)
		return &platforms.SessionModelsResponse{Models: []platforms.SessionModel{{Provider: "a", Model: "x"}}}
	}}
	reg.Register(p)
	for range 2 {
		rr := httptest.NewRecorder()
		serveSessionRoute(srv.handleSessionModels, rr, httptest.NewRequest(http.MethodGet, "/api/session/s1/models?platform=r-box:opencode", nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("GET models = %d: %s", rr.Code, rr.Body.String())
		}
	}
	if n := p.reads.Load(); n != 1 {
		t.Fatalf("owner reads = %d, want 1", n)
	}
}

type confirmingPlatform struct {
	*fakePlatform
	reads atomic.Int32
}

func (p *confirmingPlatform) ConfirmedSession(context.Context, string) bool {
	return p.reads.Load() > 0
}

// sessionCheckingPlatform fails for sessions it does not have, as adapters do.
type sessionCheckingPlatform struct{ *fakePlatform }

func (p *sessionCheckingPlatform) SessionModels(ctx context.Context, id string) (*platforms.SessionModelsResponse, error) {
	if !p.Owns(ctx, id) {
		return nil, platforms.ErrNotFound
	}
	return p.fakePlatform.SessionModels(ctx, id)
}

// Browsing an account answers from its last saved list, even for a directory
// that was never read, and announces the directory's own list when it differs.
func TestPrepareModelsOnlyAnswersFromSavedList(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	gate := make(chan struct{})
	reg.Register(&fakePlatform{
		PlatformID: "opencode",
		DirectoryCatalogFn: func(req platforms.DirectoryCatalogRequest) (*platforms.DirectoryCatalog, error) {
			name := "first"
			if req.Directory == "/other" {
				select {
				case <-gate:
				case <-t.Context().Done():
				}
				name = "other"
			}
			return &platforms.DirectoryCatalog{Models: &platforms.SessionModelsResponse{HasProviders: true,
				Models: []platforms.SessionModel{{Provider: "p", Model: name, IsAvailable: true, Reasoning: []string{"high"}}}}}, nil
		},
	})
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()
	prepare := func(dir string, modelsOnly bool) platforms.SessionModelsResponse {
		t.Helper()
		rr := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.sessionLifecycleModule().HandlePrepareSession(rr, httptest.NewRequest(http.MethodPost, "/api/sessions/prepare",
				strings.NewReader(fmt.Sprintf(`{"directory":%q,"platform":"opencode","remoteId":"local","selectedOnly":true,"modelsOnly":%t}`, dir, modelsOnly))))
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("preparing %s waited for the platform", dir)
		}
		var body struct {
			Models platforms.SessionModelsResponse `json:"models"`
		}
		if rr.Code != http.StatusOK {
			t.Fatalf("prepare = %d: %s", rr.Code, rr.Body.String())
		}
		mustUnmarshal(t, rr.Body.Bytes(), &body)
		return body.Models
	}
	prepare("/repo", false)
	borrowed := prepare("/other", true) // the platform has not answered yet
	if len(borrowed.Models) != 1 || borrowed.Models[0].Model != "first" || borrowed.HasProviders || borrowed.Models[0].Reasoning != nil {
		t.Fatalf("borrowed list = %+v", borrowed)
	}
	close(gate)
	for {
		select {
		case ev := <-sub.ch:
			if ev.event != sessionModelsEvent {
				continue
			}
			if string(ev.data) != `{"directory":"/other","platform":"opencode"}` {
				t.Fatalf("event = %s", ev.data)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no event published")
		}
		break
	}
	if got := prepare("/other", true); got.Models[0].Model != "other" || !got.HasProviders {
		t.Fatalf("after refresh = %+v", got)
	}
}

// Lists of two directories must not replace each other for a slow client.
func TestModelListEventsCoalescePerList(t *testing.T) {
	a := coalesceKey(sessionModelsEvent, []byte(`{"directory":"/a","platform":"p"}`))
	if b := coalesceKey(sessionModelsEvent, []byte(`{"directory":"/b","platform":"p"}`)); a == b {
		t.Fatalf("both directories share %q", a)
	}
}
