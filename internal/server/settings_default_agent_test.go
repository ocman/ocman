package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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
	plugin := sessionPluginDescription()
	if err := srv.stateDB.DiscoverPlugin(t.Context(), plugin, "/plugin", strings.Repeat("a", 64), nil); err != nil {
		t.Fatal(err)
	}
	data, err := srv.stateDB.PluginDataDir(t.Context(), plugin.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err = filepath.EvalSymlinks(data)
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(data, "model-workspaces", strings.Repeat("b", 64))
	active := filepath.Join(workspace, "source-1557117401")
	if err := os.MkdirAll(active, 0o700); err != nil {
		t.Fatal(err)
	}
	similarProject := filepath.Dir(data) + "-other/project"
	root := t.TempDir()
	recent, older := filepath.Join(root, "recent"), filepath.Join(root, "older")
	for _, dir := range []string{similarProject, recent, older} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{recent, older, similarProject}
	stored := slices.Concat([]string{
		active, filepath.Join(workspace, "source-2449874274"),
		filepath.Join(root, ".worktrees/recent/a"), filepath.Join(root, ".worktrees/recent/b"),
		filepath.Join(root, "deleted"),
	}, want)
	for i, dir := range stored {
		if _, err := history.Commit(t.Context(), statev2.Batch{Session: statev2.Session{Key: statev2.Key{InstanceID: "options", SessionID: dir}, Directory: dir, UpdatedAt: int64(len(stored) - i)}}); err != nil {
			t.Fatal(err)
		}
	}
	previous := defaultAgentOptions
	t.Cleanup(func() { defaultAgentOptions = previous })
	defaultAgentOptions = func(_ context.Context, _ []platforms.Platform, dirs []string) []string {
		if !slices.Equal(dirs, want) {
			t.Fatalf("agent lookup directories = %v, want %v", dirs, want)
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

func TestAgentCatalogDirectoriesAreBounded(t *testing.T) {
	root := t.TempDir()
	var stored, want []string
	for i := range 3 * maxAgentCatalogDirectories {
		project := fmt.Sprintf("project-%02d", i)
		if err := os.Mkdir(filepath.Join(root, project), 0o700); err != nil {
			t.Fatal(err)
		}
		for slug := range 5 {
			stored = append(stored, filepath.Join(root, ".worktrees", project, fmt.Sprint(slug)))
		}
		if i < maxAgentCatalogDirectories {
			want = append(want, filepath.Join(root, project))
		}
	}
	if got := agentCatalogDirectories(stored, ""); !slices.Equal(got, want) {
		t.Fatalf("agent lookup directories = %v, want the most recent projects %v", got, want)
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
