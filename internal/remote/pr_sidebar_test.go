package remote

import (
	"context"
	"net/http"
	"testing"

	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"google.golang.org/grpc/codes"
)

func TestPRSidebarSnapshotsReplaceLinksAndRetainLastSuccess(t *testing.T) {
	reg := platforms.NewRegistry()
	reg.Register(&fakePlatform{id: "opencode"})
	responses := make(chan platforms.PullRequestResponse, 5)
	responses <- platforms.PullRequestResponse{Status: 503}
	responses <- platforms.PullRequestResponse{Status: 200, Body: []byte(`invalid`)}
	responses <- platforms.PullRequestResponse{Status: 200, Body: []byte(`[{"sessionId":"ocm_00000000-0000-4000-8000-000000000001","number":42}]`)}
	responses <- platforms.PullRequestResponse{Status: 503}
	responses <- platforms.PullRequestResponse{Status: 200, Body: []byte(`[]`)}
	srv := NewServer(reg, localStubHost{}, "owner", "test").UsePullRequests(func(_ context.Context, platform string, req platforms.PullRequestRequest) platforms.PullRequestResponse {
		if platform != "opencode" || req.Operation != "sidebar-links" || req.SessionID != "" {
			t.Errorf("unexpected snapshot request: %s %+v", platform, req)
			return platforms.PullRequestResponse{Status: http.StatusBadRequest}
		}
		return <-responses
	})
	conn := connectWorkOwner(t, srv)
	p := newRemotePlatform(conn, "opencode", func() string { return "Owner" })
	if _, status := p.PullRequestSidebar(); status != platforms.PRSidebarPending {
		t.Fatalf("uninitialized cache reported %q", status)
	}
	for i, want := range []int{0, 0, 1, 1, 0} {
		if !p.syncPRSidebar(t.Context()) {
			t.Fatal("unexpected worker stop")
		}
		wantStatus := platforms.PRSidebarReady
		if i < 2 {
			wantStatus = platforms.PRSidebarPending
		}
		if rows, status := p.PullRequestSidebar(); status != wantStatus || len(rows) != want {
			t.Fatalf("sync %d: rows=%+v status=%q", i, rows, status)
		}
	}
	conn.Close()
	if _, status := p.PullRequestSidebar(); status != platforms.PRSidebarUnavailable {
		t.Fatalf("disconnected cache reported %q", status)
	}
}

func TestPRSidebarWorkerRecordsUnsupportedForConnection(t *testing.T) {
	for _, methodMissing := range []bool{false, true} {
		reg := platforms.NewRegistry()
		reg.Register(&fakePlatform{id: "opencode"})
		srv := NewServer(reg, localStubHost{}, "owner", "test").UsePullRequests(func(context.Context, string, platforms.PullRequestRequest) platforms.PullRequestResponse {
			return platforms.PullRequestResponse{Status: http.StatusBadRequest}
		})
		conn := connectWorkOwner(t, srv)
		if methodMissing {
			conn.mu.Lock()
			conn.client = archiveClient{conn.client, map[string]func(*pb.CallReq) (*pb.JsonResp, error){"PullRequestOperation": failWith(codes.Unimplemented)}}
			conn.mu.Unlock()
		}
		p := newRemotePlatform(conn, "opencode", nil)
		if p.syncPRSidebar(t.Context()) {
			t.Fatal("unsupported operation should stop the worker for this connection")
		}
		if rows, status := p.PullRequestSidebar(); status != platforms.PRSidebarUnsupported || len(rows) != 0 {
			t.Fatalf("unsupported snapshot: rows=%v status=%q", rows, status)
		}
		if _, status := newRemotePlatform(conn, "opencode", nil).PullRequestSidebar(); status != platforms.PRSidebarPending {
			t.Fatalf("a new adapter did not start pending: %q", status)
		}
	}
}

func TestCachedForgeRemotesAreScopedToTheCheckoutOwner(t *testing.T) {
	m := &Manager{inventory: map[string][]ProjectIdentity{
		"box":   {{Dir: "/repo", ForgeRemotes: []forge.Remote{{Name: "upstream", Host: "github.com", Repo: "Org/Repo"}}}},
		"other": {{Dir: "/repo", ForgeRemotes: []forge.Remote{{Name: "origin", Host: "github.com", Repo: "Other/Repo"}}}},
	}}
	if rows, ok := m.CachedForgeRemotes("box", "/repo/.worktrees/repo/topic", "/repo"); !ok || len(rows) != 1 || rows[0].Name != "upstream" || rows[0].Repo != "Org/Repo" {
		t.Fatalf("worktree remotes=%+v ok=%t", rows, ok)
	}
	if rows, ok := m.CachedForgeRemotes("unknown", "/repo", "/repo"); ok || len(rows) != 0 {
		t.Fatalf("borrowed remotes=%+v ok=%t", rows, ok)
	}
}
