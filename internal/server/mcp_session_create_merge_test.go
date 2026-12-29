package server

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

func TestMCPCreateSessionFollowsProjectMerges(t *testing.T) {
	srv := testServer(t)
	host := &mcpCreateHost{ensureHost: &ensureHost{ensure: func(_ context.Context, req hostsvc.EnsureProjectOpencodeRequest) (*hostsvc.EnsureRuntimeResult, error) {
		return &hostsvc.EnsureRuntimeResult{Endpoint: "http://127.0.0.1:6620", RepoRoot: req.ProjectDir}, nil
	}}, capable: true}
	srv.hostRouter = hostsvc.NewRouter(host)
	host.trees = []git.Worktree{{Path: "/src/new", Main: true}, {Path: "/tmp/linked"}}
	reg := platforms.NewRegistry()
	reg.Register(&fakePlatform{PlatformID: "opencode",
		SessionFn: func(id string) (*platforms.SessionDetail, error) {
			return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/data/old"}}, nil
		},
		CreateSessionFn: func(platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
			return &platforms.CreateSessionResponse{ID: "ses-new"}, nil
		},
		SendMessageFn: func(platforms.SendMessageRequest) error { return nil },
	})
	srv.registry = reg
	for source, target := range map[string]state.ProjectMergeTarget{
		"/data/old":   {Key: state.ProjectMergeKey("", "/src/new"), Directory: "/src/new"},
		"/tmp/linked": {Key: state.ProjectMergeKey("", "/src/new"), Directory: "/src/new"},
		"/data/away":  {Key: state.ProjectMergeKey("box", "/src/new"), Directory: "/src/new", RemoteID: "box"},
	} {
		if err := srv.stateDB.MergeProjects(t.Context(), []string{state.ProjectMergeKey("", source)}, target); err != nil {
			t.Fatal(err)
		}
	}
	inPlace := false
	for _, tc := range []struct {
		name, directory, caller string
		worktree                *bool
		want                    string
	}{
		{"merged directory", "/data/old", "", nil, "/src/new"},
		{"merged caller project", "", "ses-caller", nil, "/src/new"},
		{"merged caller project in place", "", "ses-caller", &inPlace, "/src/new"},
		{"given directory kept in place", "/data/old", "", &inPlace, "/data/old"},
		{"existing worktree of a merged project", "/data/.worktrees/old/topic", "", nil, "/data/.worktrees/old/topic"},
		{"merged worktree outside the managed directory", "/tmp/linked", "", nil, "/tmp/linked"},
		{"merged into another machine", "/data/away", "", nil, "/data/away"},
		{"unmerged", "/src/other", "", nil, "/src/other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := (sessionMCPService{srv}).CreateSession(t.Context(), internalmcp.CreateSessionRequest{
				Prompt: "go", Directory: tc.directory, Platform: "opencode", SessionID: tc.caller, Worktree: tc.worktree,
			})
			if err != nil || got.Directory != tc.want {
				t.Fatalf("directory = %q, %v, want %q", got.Directory, err, tc.want)
			}
		})
	}

	// Without knowing whether it is a worktree, neither checkout is safe to use.
	host.treesErr = errors.New("git failed")
	if got, err := (sessionMCPService{srv}).CreateSession(t.Context(), internalmcp.CreateSessionRequest{Prompt: "go", Directory: "/data/old", Platform: "opencode"}); !errors.Is(err, host.treesErr) || got.SessionID != "" {
		t.Fatalf("worktree probe failure = %+v, %v", got, err)
	}
	host.treesErr = git.ErrNotARepo
	if got, err := (sessionMCPService{srv}).CreateSession(t.Context(), internalmcp.CreateSessionRequest{Prompt: "go", Directory: "/data/old", Platform: "opencode"}); err != nil || got.Directory != "/src/new" {
		t.Fatalf("merged plain directory = %+v, %v", got, err)
	}
}
