package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2"
)

func TestDefaultAgentOptionsIncludeStoredDirectories(t *testing.T) {
	srv, _, _ := identityHTTPFixture(t)
	history := srv.historyAnalytics.Store
	if err := history.RegisterInstance(t.Context(), statev2.Instance{ID: "options", OwnerID: "owner", Platform: "test", SourceKey: "options"}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"/alpha", "/beta"} {
		if _, err := history.Commit(t.Context(), statev2.Batch{Session: statev2.Session{Key: statev2.Key{InstanceID: "options", SessionID: dir}, Directory: dir}}); err != nil {
			t.Fatal(err)
		}
	}
	previous := defaultAgentOptions
	t.Cleanup(func() { defaultAgentOptions = previous })
	defaultAgentOptions = func(_ context.Context, _ []platforms.Platform, dirs []string) []string {
		if strings.Join(dirs, ",") != "/alpha,/beta" {
			t.Fatal(dirs)
		}
		return []string{"custom"}
	}
	rec := httptest.NewRecorder()
	serveSetting(srv.defaultAgentSetting()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"agents":["custom"]`) {
		t.Fatal(rec.Body)
	}
	if err := history.Close(); err != nil {
		t.Fatal(err)
	}
	defaultAgentOptions = func(_ context.Context, _ []platforms.Platform, dirs []string) []string {
		if len(dirs) != 0 {
			t.Fatal(dirs)
		}
		return []string{"build", "plan"}
	}
	rec = httptest.NewRecorder()
	serveSetting(srv.defaultAgentSetting()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"agents":["build","plan"]`) {
		t.Fatal(rec.Body)
	}
}

func TestSettingsSaveInvalidation(t *testing.T) {
	srv := &Server{stateDB: statetest.Open(t, ModuleSchemas()...), broadcastHub: newBroadcastHub()}
	sub, unsubscribe := srv.broadcastHub.subscribe()
	defer unsubscribe()
	for _, tc := range []struct {
		method, body string
		event        bool
	}{{"GET", "", false}, {"POST", `{"defaultAgent":"plan"}`, true}, {"POST", `{"defaultAgent":""}`, false}} {
		rec := httptest.NewRecorder()
		srv.settingsHandler(serveSetting(srv.defaultAgentSetting()).ServeHTTP)(rec, httptest.NewRequest(tc.method, "/", strings.NewReader(tc.body)))
		select {
		case event := <-sub.ch:
			if !tc.event || event.event != "ocman.settings.changed" {
				t.Fatalf("unexpected event: %+v", event)
			}
		case <-time.After(20 * time.Millisecond):
			if tc.event {
				t.Fatal("missing invalidation event")
			}
		}
	}
}
