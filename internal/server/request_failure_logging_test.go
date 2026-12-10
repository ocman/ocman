package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/srvtiming"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func TestSessionPreparationRejectionDoesNotWarn(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	oldLevel := log.GetLevel()
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks); log.SetLevel(oldLevel) })
	hook := logtest.NewGlobal()
	log.SetLevel(log.InfoLevel)
	s := (&Server{}).WithSessionPreparation(func(context.Context) error { return nil })
	h := withRequestTiming(s.withSessionReadiness(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("session route reached during preparation")
	})))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/session-drafts", nil))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "2" || !strings.Contains(w.Body.String(), `"session_preparing"`) {
		t.Fatalf("unexpected preparation response: %d %v %s", w.Code, w.Header(), w.Body)
	}
	if entries := hook.AllEntries(); len(entries) != 0 {
		t.Fatalf("expected preparation rejection warned: %v", entries)
	}
}

func TestSyncingHistory503IsNotLoggedAsFailure(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	oldLevel := log.GetLevel()
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks); log.SetLevel(oldLevel) })
	hook := logtest.NewGlobal()
	log.SetLevel(log.InfoLevel)
	h := withRequestTiming(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		httpx.WritePlatformError(w, "fetching stored conversation", platforms.ErrHistorySyncing)
	}))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/session/s1", nil))
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get(httpx.ConversationErrorHeader) != "history-syncing" {
		t.Fatalf("syncing response = %d, %v", rr.Code, rr.Header())
	}
	if entries := hook.AllEntries(); len(entries) != 0 {
		t.Fatalf("syncing history warned: %v", entries)
	}
}

func TestRequestFailuresVisibleWithoutDebug(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	oldLevel := log.GetLevel()
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks); log.SetLevel(oldLevel) })
	hook := logtest.NewGlobal()
	log.SetLevel(log.InfoLevel)
	for _, code := range []int{500, 502, 503, 504} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			hook.Reset()
			mux := http.NewServeMux()
			mux.HandleFunc("POST /api/session/{id}/send", func(w http.ResponseWriter, r *http.Request) {
				srvtiming.Record(r.Context(), "upstream", 20*time.Millisecond, "")
				w.WriteHeader(code)
				w.WriteHeader(http.StatusOK) // log the committed status, not the last attempted one
			})
			req := httptest.NewRequest(http.MethodPost, "/api/session/s1/send?token=SECRET", strings.NewReader("SECRET body"))
			req.Header.Set("Authorization", "Bearer SECRET")
			rr := httptest.NewRecorder()
			withRequestTiming(mux).ServeHTTP(rr, req)
			entries := hook.AllEntries()
			if len(entries) != 1 {
				t.Fatalf("want one default-level failure log, got %v", entries)
			}
			e := entries[0]
			if e.Level != log.WarnLevel || e.Data["status"] != code || e.Data["method"] != "POST" || e.Data["path"] != "/api/session/s1/send" || e.Data["route"] != "POST /api/session/{id}/send" || e.Data["timings"] == nil || e.Data["duration_ms"] == nil {
				t.Errorf("incomplete failure context: %+v", e)
			}
			text, err := e.String()
			if err != nil || strings.Contains(text, "SECRET") {
				t.Errorf("request secrets logged: %q %v", text, err)
			}
			if rr.Code != code {
				t.Errorf("response changed: %d", rr.Code)
			}
		})
	}
}

// A 5xx that declares itself expected backpressure (headerExpectedRejection,
// e.g. the /api/events admission cap) never reaches WARN — a reconnect
// storm must not bury genuine warnings — while an unmarked 5xx still
// warns exactly as before.
func TestExpectedRejection5xxStaysBelowWarn(t *testing.T) {
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	oldLevel := log.GetLevel()
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks); log.SetLevel(oldLevel) })
	hook := logtest.NewGlobal()
	reject := func(w http.ResponseWriter, marked bool) {
		if marked {
			w.Header().Set(headerExpectedRejection, "sse-at-cap")
		}
		http.Error(w, "too many event subscribers: maximum is 64", http.StatusServiceUnavailable)
	}
	run := func(marked bool) {
		log.SetLevel(log.InfoLevel)
		hook.Reset()
		h := withRequestTiming(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reject(w, marked) }))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/events", nil))
	}
	t.Run("marked stays quiet at info", func(t *testing.T) {
		run(true)
		if entries := hook.AllEntries(); len(entries) != 0 {
			t.Fatalf("expected rejection warned: %v", entries)
		}
	})
	t.Run("marked visible at debug", func(t *testing.T) {
		log.SetLevel(log.DebugLevel)
		hook.Reset()
		h := withRequestTiming(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reject(w, true) }))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/events", nil))
		entries := hook.AllEntries()
		if len(entries) != 1 || entries[0].Level != log.DebugLevel {
			t.Fatalf("expected rejection not debug-visible: %v", entries)
		}
	})
	t.Run("unmarked still warns", func(t *testing.T) {
		run(false)
		entries := hook.AllEntries()
		if len(entries) != 1 || entries[0].Level != log.WarnLevel {
			t.Fatalf("unmarked 503 lost its warning: %v", entries)
		}
	})
}
