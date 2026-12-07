package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sidebar"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/statev2/statev2test"
	"github.com/ocman/ocman/internal/webui"
)

type historyBenchAdapter struct {
	*fakePlatform
	reader *sidebar.Reader
	scope  sidebar.Scope
}

func (a *historyBenchAdapter) SidebarSource(context.Context) (platforms.SidebarSource, error) {
	return platforms.SidebarSource(a.scope), nil
}

func (a *historyBenchAdapter) SidebarSessionsFor(ctx context.Context, sources []platforms.SidebarSource, q platforms.SidebarQuery) ([]db.Session, error) {
	scopes := make([]sidebar.Scope, len(sources))
	for i, scope := range sources {
		scopes[i] = sidebar.Scope(scope)
	}
	return a.reader.SessionsFor(ctx, scopes, q)
}

func (a *historyBenchAdapter) SidebarSessions(ctx context.Context, q platforms.SidebarQuery) ([]db.Session, error) {
	rows, err := a.reader.Sessions(ctx, a.scope, q)
	if err != nil {
		return nil, err
	}
	// Round-trip owner replies through the same JSON row representation, but
	// keep network/agent discovery out of the reproducible local workload.
	raw, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	var result []db.Session
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	for i := range result {
		result[i].RemoteID, result[i].RemoteName = a.scope.Owner, a.scope.Owner
	}
	return result, nil
}

func seedHistoryBenchOwner(t testing.TB, core *state.DB, corePath string, index, stride int) *historyBenchAdapter {
	t.Helper()
	ctx := t.Context()
	owner := fmt.Sprintf("machine-%d", index)
	platform := platforms.ID("opencode")
	if index > 0 {
		platform = platforms.ID(platforms.CompoundPlatformID(owner, string(platform)))
	}
	history := statev2test.Open(t)
	if err := history.RegisterInstance(ctx, statev2.Instance{ID: "instance", OwnerID: owner, Platform: "opencode", SourceKey: "source"}); err != nil {
		t.Fatal(err)
	}
	const inventory = `WITH RECURSIVE n(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM n WHERE i<11999),
	fixture AS (SELECT i, printf('ocm_%08x-1234-4123-a123-%012x', ?, i*503) id,
	CASE i%5 WHEN 0 THEN 'Investigate upload retries' WHEN 1 THEN 'Update dashboard accessibility'
	WHEN 2 THEN 'Fix flaky integration tests' WHEN 3 THEN 'Trace slow Git checkouts' ELSE 'Review cache invalidation' END || ' #' || i title,
	printf('/home/operator/workspace/project-%02d',i%37) dir,
	? - (i * ? + ?) * 120000 updated,
	CASE WHEN i%19=4 THEN printf('ocm_%08x-1234-4123-a123-%012x', ?, (i-4)*503) ELSE '' END parent
	FROM n) `
	now := time.Now().UnixMilli()
	args := []any{index, now, stride, index, index}
	coreArgs := append(append([]any(nil), args...), owner)
	if _, err := core.SQL().ExecContext(ctx, inventory+`INSERT INTO session_catalog
	(id,owner_id,platform,directory,title,origin,origin_id,creation_state,source_key,native_id,created_at,updated_at,parent_id)
	SELECT id,?,'opencode',dir,title,CASE WHEN i%11=0 THEN 'routine' ELSE 'user' END,
	CASE WHEN i%11=0 THEN 'nightly' ELSE '' END,'ready','source',printf('native-%d',i),updated-900000,updated,NULLIF(parent,'') FROM fixture`, coreArgs...); err != nil {
		t.Fatalf("seed catalogue: %v", err)
	}
	conn, err := sql.Open("sqlite", history.FilePath())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, inventory+`INSERT INTO session
	(instance_id,id,title,directory,created_at,updated_at,source_deleted,revision,extensions,parent_id,project_id,read_format,is_subagent)
	SELECT 'instance',id,title,dir,updated-900000,updated,0,1,'{}',parent,printf('project-%02d',i%37),1,0 FROM fixture;
	INSERT INTO session_sidebar SELECT instance_id,id,title,directory,project_id,parent_id,created_at,updated_at,updated_at,0,0,0,directory,'','assistant','stop','' FROM session`, args...); err != nil {
		t.Fatalf("seed history: %v", err)
	}
	for i := 6; i < 1200; i += 23 {
		if err := core.ArchiveSession(ctx, "opencode", fmt.Sprintf("ocm_%08x-1234-4123-a123-%012x", index, i*503), now); err != nil {
			t.Fatal(err)
		}
	}
	if err := core.PinSession(ctx, "opencode", fmt.Sprintf("ocm_%08x-1234-4123-a123-%012x", index, 10001*503)); err != nil {
		t.Fatal(err)
	}
	inst := statev2.Instance{OwnerID: owner, Platform: "opencode", SourceKey: "source"}
	if err := history.BeginSidebarGeneration(ctx, inst, "bench"); err != nil {
		t.Fatal(err)
	}
	observed := map[string]statev2.SidebarObservation{}
	for i := 0; i < 12; i++ {
		observed[fmt.Sprintf("native-%d", i*119)] = statev2.SidebarObservation{Status: "busy", PendingPermission: i%3 == 0}
	}
	if err := history.ReplaceSidebarObservations(ctx, inst, "bench", now+time.Hour.Milliseconds(), observed); err != nil {
		t.Fatal(err)
	}
	r, err := sidebar.OpenLive(history.FilePath(), corePath, history.SidebarLiveJSON)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return &historyBenchAdapter{fakePlatform: &fakePlatform{PlatformID: string(platform)}, reader: r,
		scope: sidebar.Scope{Owner: owner, Platform: "opencode", Source: "source", Generation: "bench"}}
}

func historyBenchServer(t testing.TB, owners int) *Server {
	t.Helper()
	reg := platforms.NewRegistry()
	var core *state.DB
	for i := 0; i < owners; i++ {
		path := statetest.Path(t, ModuleSchemas()...)
		ownerCore, err := state.Open(path, ModuleSchemas()...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ownerCore.Close() })
		if i == 0 {
			core = ownerCore
		}
		reg.Register(seedHistoryBenchOwner(t, ownerCore, path, i, owners))
	}
	return New(nil, core, "127.0.0.1:0", reg, nil)
}

func BenchmarkSessionHistoryPage(b *testing.B) {
	for _, owners := range []int{1, 4} {
		b.Run(fmt.Sprintf("owners=%d", owners), func(b *testing.B) {
			s := historyBenchServer(b, owners)
			for _, tc := range []struct{ name, query string }{
				{"list", ""}, {"sidebar", "&sinceHours=72&sticky=1&limit=500"},
				{"list-50", "&limit=50"}, {"sidebar-50", "&sinceHours=72&sticky=1&limit=50"},
			} {
				b.Run(tc.name, func(b *testing.B) {
					r := httptest.NewRequest(http.MethodGet, "/api/sessions?view=sidebar"+tc.query, nil)
					checkHistoryBenchOwners(b, s, r, owners)
					r.Header.Set("Accept-Encoding", "gzip")
					var bytes int
					for b.Loop() {
						s.sessionSnapshots.invalidate()
						w := &historyBenchResponse{header: make(http.Header), status: http.StatusOK}
						s.handleSessions(w, r)
						if w.status != 200 {
							b.Fatalf("status %d", w.status)
						}
						bytes = w.bytes
					}
					b.ReportMetric(float64(bytes), "body-B")
				})
			}
		})
	}
}

func checkHistoryBenchOwners(b *testing.B, s *Server, r *http.Request, owners int) {
	b.Helper()
	w := httptest.NewRecorder()
	s.handleSessions(w, r)
	var rows []db.Session
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || w.Code != http.StatusOK {
		b.Fatalf("fixture validation: status %d, decode error %v", w.Code, err)
	}
	present := make(map[string]bool)
	for _, row := range rows {
		present[row.RemoteID] = true
	}
	for i := 0; i < owners; i++ {
		want := fmt.Sprintf("machine-%d", i)
		if i == 0 {
			want = "local"
		}
		if !present[want] {
			b.Fatalf("owner %s missing from %s: %v", want, r.URL, present)
		}
	}
}

type historyBenchResponse struct {
	header        http.Header
	status, bytes int
}

func (w *historyBenchResponse) Header() http.Header    { return w.header }
func (w *historyBenchResponse) WriteHeader(status int) { w.status = status }
func (w *historyBenchResponse) Write(p []byte) (int, error) {
	w.bytes += len(p)
	return len(p), nil
}

// TestServeSessionHistoryFixture is opt-in. The browser test fetches real
// session data while stubbing unrelated APIs and running the embedded build.
func TestServeSessionHistoryFixture(t *testing.T) {
	if os.Getenv("OCMAN_SERVE_SESSION_HISTORY") != "1" {
		t.Skip("opt-in browser fixture")
	}
	for _, owners := range []int{1, 4} {
		s := historyBenchServer(t, owners)
		assets := http.FileServerFS(webui.MustFS())
		h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/sessions" && r.URL.Query().Get("view") == "sidebar" {
				// Simulate arrival after server-side invalidation for each cold visit.
				s.sessionSnapshots.invalidate()
				// Throttle only the list payload; keep conversation and asset transfer out.
				s.handleSessions(historyBenchLink{w}, r)
				return
			}
			if !strings.Contains(r.URL.Path, ".") {
				r.URL.Path = "/"
			}
			assets.ServeHTTP(w, r)
		}))
		defer h.Close()
		fmt.Printf("SESSION_HISTORY_%d=%s\n", owners, h.URL)
	}
	// The benchmark runner holds stdin open while it runs Playwright.
	_, _ = io.Copy(io.Discard, os.Stdin)
}

type historyBenchLink struct{ http.ResponseWriter }

func (w historyBenchLink) Write(body []byte) (int, error) {
	// 70 ms latency and 200 kB/s. The benchmark measures the time until
	// the browser can consume the whole JSON response, so pace the body
	// before writing it rather than holding a connection across chunks.
	time.Sleep(70*time.Millisecond + time.Duration(len(body))*time.Second/200_000)
	return w.ResponseWriter.Write(body)
}
