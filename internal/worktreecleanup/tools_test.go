package worktreecleanup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	mcplib "github.com/mark3labs/mcp-go/mcp"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/mcpauth"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
)

// guardedHost is a machine whose guards the test decides.
type guardedHost struct {
	*cleanupHost
	id         string
	details    []hostsvc.WorktreeDetail
	inspectErr error
	requests   []hostsvc.WorktreeRemovalRequest
	removal    *hostsvc.WorktreeRemoval
	removeErr  error
	onRemove   func()
}

func (h *guardedHost) RemoteID() string { return h.id }
func (h *guardedHost) InspectWorktrees(context.Context, string) ([]hostsvc.WorktreeDetail, error) {
	return h.details, h.inspectErr
}
func (h *guardedHost) RemoveGuardedWorktree(_ context.Context, req hostsvc.WorktreeRemovalRequest) (*hostsvc.WorktreeRemoval, error) {
	h.requests = append(h.requests, req)
	if h.onRemove != nil {
		h.onRemove()
	}
	return h.removal, h.removeErr
}

// olderHost predates guarded removal: only force-capable removal exists.
type olderHost struct {
	hostsvc.Host
	t *testing.T
}

func (olderHost) RemoteID() string { return "box" }
func (olderHost) ListWorktrees(context.Context, string) ([]git.Worktree, error) {
	return []git.Worktree{{Path: "/projects/repo", Main: true, Branch: "main"}, {Path: testPath, Branch: "retained"}}, nil
}
func (h olderHost) RemoveWorktree(context.Context, hostsvc.RemoveWorktreeRequest) error {
	h.t.Error("fell back to unguarded removal")
	return nil
}

type toolFixture struct {
	*fixture
	local, box *guardedHost
	router     *hostsvc.Router
	callerDir  string
	callerErr  error
	header     http.Header
}

func newToolFixture(t *testing.T) *toolFixture {
	t.Helper()
	f := &toolFixture{fixture: newFixture(t), callerDir: "/projects/repo"}
	details := []hostsvc.WorktreeDetail{
		{Worktree: git.Worktree{Path: "/projects/repo", Branch: "main", Head: "aaa", Main: true}, State: git.StateDirty},
		{Worktree: git.Worktree{Path: testPath, Branch: "retained", Head: "abc"}, State: git.StateClean, Managed: true},
	}
	done := &hostsvc.WorktreeRemoval{Removed: true, Branch: "retained", Head: "abc"}
	f.local = &guardedHost{cleanupHost: f.h, id: "local", details: details, removal: done}
	f.box = &guardedHost{cleanupHost: f.h, id: "box", details: details, removal: done}
	f.router = hostsvc.NewRouter(f.local)
	f.router.RegisterRemote("box", f.box)
	f.m.d.Router = func() *hostsvc.Router { return f.router }
	f.m.d.Caller = func(_ context.Context, kind, id string) (*db.Session, error) {
		if kind != "claudecode" || id != "native" {
			t.Errorf("caller = %s %s", kind, id)
		}
		return &db.Session{ID: "ocm_caller", Directory: f.callerDir}, f.callerErr
	}
	f.header = http.Header{}
	f.header.Set(mcpauth.CallerPlatformHeader, "claudecode")
	f.header.Set(mcpauth.CallerSessionHeader, "native")
	return f
}

func (f *toolFixture) call(t *testing.T, args map[string]any) (string, bool) {
	t.Helper()
	req := mcplib.CallToolRequest{Header: f.header}
	req.Params.Name, req.Params.Arguments = "worktrees", args
	result, err := f.m.Tools()[0].Handler(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	return testutil.ResultText(result), result.IsError
}

func (f *toolFixture) list(t *testing.T, remoteID string) worktreeListResult {
	t.Helper()
	text, failed := f.call(t, map[string]any{"action": "list", "directory": "/projects/repo", "remote_id": remoteID, "intent": "Find old worktrees"})
	var out worktreeListResult
	if err := json.Unmarshal([]byte(text), &out); err != nil || failed {
		t.Fatalf("list = %s, %v", text, err)
	}
	return out
}

func (f *toolFixture) remove(t *testing.T, remoteID string) (worktreeRemovalResult, string, bool) {
	t.Helper()
	text, failed := f.call(t, map[string]any{"action": "remove", "directory": "/projects/repo", "remote_id": remoteID, "path": testPath})
	var out worktreeRemovalResult
	_ = json.Unmarshal([]byte(text), &out)
	return out, text, failed
}

func TestWorktreesToolList(t *testing.T) {
	f := newToolFixture(t)
	f.p.SessionList = []db.Session{
		{ID: "idle", Title: "Idle", Directory: testPath, TimeUpdated: 300, Status: db.StatusDone},
		{ID: "older", Directory: testPath, TimeUpdated: 100, Status: db.StatusDone},
		{ID: "asks", Directory: testPath + "/sub", TimeUpdated: 50, Status: db.StatusBusy, PendingQuestion: true},
		{ID: "subagent", SourceChild: true, Directory: testPath, TimeUpdated: 400, Status: db.StatusDone},
		{ID: "elsewhere", Directory: "/other", TimeUpdated: 500, Status: db.StatusBusy},
		{ID: "main", Directory: "/projects/repo/internal", TimeUpdated: 10, Status: db.StatusBusy},
	}
	queueFor(t, f.fixture, "fake", "older")
	got := f.list(t, "local")
	if got.RemoteID != "local" || got.SessionsIncomplete || len(got.Worktrees) != 2 {
		t.Fatalf("list = %+v", got)
	}
	main, linked := got.Worktrees[0], got.Worktrees[1]
	if !main.Main || main.Managed || main.State != git.StateDirty || main.SessionCount != 1 || main.Sessions[0].ID != "main" {
		t.Errorf("main checkout = %+v", main)
	}
	if linked.Main || !linked.Managed || linked.State != git.StateClean || linked.Branch != "retained" || linked.Head != "abc" {
		t.Errorf("worktree = %+v", linked)
	}
	want := []sessionView{{ID: "older", Platform: "fake", Status: db.StatusDone, Queued: true}, {ID: "asks", Platform: "fake", Status: db.StatusWaiting}, {ID: "idle", Platform: "fake", Title: "Idle", Status: db.StatusDone}}
	if fmt.Sprint(linked.Sessions) != fmt.Sprint(want) {
		t.Errorf("sessions = %+v, want %+v", linked.Sessions, want)
	}
}

func TestWorktreesToolListLimitsSessions(t *testing.T) {
	f := newToolFixture(t)
	f.p.SessionList = nil
	for i := range maxListedSessions + 5 {
		f.p.SessionList = append(f.p.SessionList, db.Session{ID: fmt.Sprint(i), Directory: testPath, TimeUpdated: int64(i), Status: db.StatusDone})
	}
	// The oldest session is the one that blocks removal, so it must be listed.
	queueFor(t, f.fixture, "fake", "0")
	linked := f.list(t, "local").Worktrees[1]
	if linked.SessionCount != maxListedSessions+5 || len(linked.Sessions) != maxListedSessions || linked.Sessions[0].ID != "0" || linked.Sessions[1].ID != fmt.Sprint(maxListedSessions+4) {
		t.Fatalf("count %d, listed %d, first %+v", linked.SessionCount, len(linked.Sessions), linked.Sessions[0])
	}
}

func TestWorktreesToolListsTheChosenMachine(t *testing.T) {
	f := newToolFixture(t)
	f.m.d.Entries = remoteEntries(f.fixture, db.Session{ID: "r1", Directory: testPath, Status: db.StatusDone})
	got := f.list(t, "box")
	if sessions := got.Worktrees[1].Sessions; got.RemoteID != "box" || len(sessions) != 1 || sessions[0].ID != "r1" || sessions[0].Platform != "r-box:fake" {
		t.Fatalf("remote list = %+v", got)
	}
	if sessions := f.list(t, "local").Worktrees[1].Sessions; len(sessions) != 1 || sessions[0].ID != "s1" {
		t.Fatalf("local sessions = %+v", sessions)
	}
	queueFor(t, f.fixture, "r-box:fake", "r1")
	if sessions := f.list(t, "box").Worktrees[1].Sessions; !sessions[0].Queued {
		t.Fatalf("missed a message held here for a remote session: %+v", sessions)
	}
	// An older machine is still listed, without claiming to know its state.
	f.router.RegisterRemote("box", olderHost{t: t})
	if linked := f.list(t, "box").Worktrees[1]; linked.State != git.StateUnknown || linked.Managed || linked.Path != testPath {
		t.Fatalf("older machine = %+v", linked)
	}
	f.p.SessionsErr = errors.New("history offline")
	if !f.list(t, "local").SessionsIncomplete {
		t.Fatal("hid missing sessions")
	}
}

func TestWorktreesToolRemoves(t *testing.T) {
	f := newToolFixture(t)
	got, text, failed := f.remove(t, "local")
	if failed || !got.Removed || got.Path != testPath || got.Branch != "retained" || got.Refusal != nil {
		t.Fatalf("local removal = %s", text)
	}
	want := hostsvc.WorktreeRemovalRequest{Dir: "/projects/repo", Path: testPath, CallerDirectory: "/projects/repo"}
	if len(f.local.requests) != 1 || f.local.requests[0] != want || len(f.box.requests) != 0 {
		t.Fatalf("requests = %+v / %+v", f.local.requests, f.box.requests)
	}
	// The caller runs on this machine, so its path means nothing elsewhere.
	f.callerDir = testPath
	want.CallerDirectory = ""
	if got, text, failed := f.remove(t, "box"); failed || !got.Removed || len(f.box.requests) != 1 || f.box.requests[0] != want {
		t.Fatalf("remote removal = %s, %+v", text, f.box.requests)
	}
	assertActivityLeaseReleased(t, f.fixture)
}

func TestWorktreesToolFencesARemoteRemoval(t *testing.T) {
	f := newToolFixture(t)
	f.box.onRemove = func() {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		if _, release, err := f.store.TryWorktreeMaintenance(ctx, state.WorktreeScope{}); err == nil {
			release()
			t.Error("new messages could be queued while the owner was removing")
		}
	}
	if got, text, _ := f.remove(t, "box"); !got.Removed || len(f.box.requests) != 1 {
		t.Fatalf("remote removal = %s", text)
	}
}

// The hub's receipt from an earlier cleanup attempt names an outdated commit,
// which would block the session's next message from here.
func TestWorktreesToolDropsTheHubsOutdatedReceipt(t *testing.T) {
	f := newToolFixture(t)
	f.m.d.Entries = remoteEntries(f.fixture, db.Session{ID: "r1", Directory: testPath, Status: db.StatusDone})
	if err := f.m.remember(t.Context(), "box", hostsvc.WorktreeCheckpoint{Project: "/projects/repo", Path: testPath, Branch: "retained", Head: "outdated"}); err != nil {
		t.Fatal(err)
	}
	f.box.removeErr = errors.New("connection reset")
	f.remove(t, "box")
	if got, err := f.m.checkpoint(t.Context(), "box", testPath); err != nil || got == nil {
		t.Fatalf("unconfirmed removal dropped the receipt: %+v, %v", got, err)
	}
	f.box.removeErr = nil
	if got, text, _ := f.remove(t, "box"); !got.Removed {
		t.Fatalf("remote removal = %s", text)
	}
	if got, err := f.m.checkpoint(t.Context(), "box", testPath); err != nil || got != nil {
		t.Fatalf("outdated receipt kept: %+v, %v", got, err)
	}
}

func TestWorktreesToolReportsTheGuard(t *testing.T) {
	f := newToolFixture(t)
	f.local.removal = &hostsvc.WorktreeRemoval{Refusal: &git.WorktreeRefusal{Guard: git.GuardSessionBusy, Reason: "session is busy", SessionID: "s1"}}
	got, text, failed := f.remove(t, "local")
	if !failed || got.Removed || got.Refusal == nil || got.Refusal.Guard != git.GuardSessionBusy || got.Refusal.SessionID != "s1" {
		t.Fatalf("refusal = %s", text)
	}
}

// Messages for a remote session can be held here, where its owner cannot see them.
func TestWorktreesToolChecksWorkHeldForARemote(t *testing.T) {
	for _, tc := range []struct {
		name, guard string
		row         db.Session
		setup       func(*testing.T, *toolFixture)
	}{
		{name: "queued here", guard: git.GuardSessionQueued, setup: func(t *testing.T, f *toolFixture) { queueFor(t, f.fixture, "r-box:fake", "r1") }},
		{name: "busy", guard: git.GuardSessionBusy, row: db.Session{Status: db.StatusBusy}},
		{name: "queue unreadable", guard: git.GuardUnverified, setup: func(t *testing.T, f *toolFixture) { execFixtureSQL(t, f.fixture, "DROP TABLE queued_message") }},
		{name: "inventory unreadable", guard: git.GuardUnverified, setup: func(_ *testing.T, f *toolFixture) {
			f.m.d.Ready = func(id string) bool { return id != "r-box:fake" }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newToolFixture(t)
			row := db.Session{ID: "r1", Directory: testPath, Status: db.StatusDone}
			if tc.row.Status != "" {
				row.Status = tc.row.Status
			}
			f.m.d.Entries = remoteEntries(f.fixture, row)
			if tc.setup != nil {
				tc.setup(t, f)
			}
			got, text, failed := f.remove(t, "box")
			if !failed || got.Refusal == nil || got.Refusal.Guard != tc.guard || len(f.box.requests) != 0 {
				t.Fatalf("removal = %s, asked the owner %d times", text, len(f.box.requests))
			}
			assertActivityLeaseReleased(t, f.fixture)
		})
	}
}

func TestWorktreesToolFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name, remote, want string
		setup              func(*testing.T, *toolFixture)
	}{
		{name: "disconnected machine", remote: "gone", want: "not connected"},
		{name: "machine drops", remote: "box", want: "not connected", setup: func(_ *testing.T, f *toolFixture) { f.box.removeErr = platforms.ErrRemoteOffline }},
		{name: "older machine", remote: "box", want: "cannot enforce", setup: func(t *testing.T, f *toolFixture) { f.router.RegisterRemote("box", olderHost{t: t}) }},
		{name: "older machine behind a connection", remote: "box", want: "cannot enforce", setup: func(_ *testing.T, f *toolFixture) { f.box.removeErr = platforms.ErrUnsupported }},
		{name: "not a repository", remote: "local", want: "not a git repository", setup: func(_ *testing.T, f *toolFixture) { f.local.removeErr = git.ErrNotARepo }},
		{name: "git failed", remote: "local", want: "was not confirmed", setup: func(_ *testing.T, f *toolFixture) { f.local.removeErr = errors.New("disk full") }},
		{name: "unknown caller", remote: "local", want: "calling session is unknown", setup: func(_ *testing.T, f *toolFixture) { f.header = nil }},
		{name: "malformed caller", remote: "local", want: "invalid MCP caller", setup: func(_ *testing.T, f *toolFixture) { f.header.Del(mcpauth.CallerPlatformHeader) }},
		{name: "caller not catalogued yet", remote: "local", want: "retry shortly", setup: func(_ *testing.T, f *toolFixture) { f.callerErr = sessioncatalog.ErrNotFound }},
		{name: "caller lookup failed", remote: "local", want: "could not verify", setup: func(_ *testing.T, f *toolFixture) { f.callerErr = errors.New("offline") }},
		{name: "caller without a directory", remote: "local", want: "could not verify", setup: func(_ *testing.T, f *toolFixture) { f.callerDir = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newToolFixture(t)
			if tc.setup != nil {
				tc.setup(t, f)
			}
			_, text, failed := f.remove(t, tc.remote)
			if !failed || !strings.Contains(text, tc.want) {
				t.Fatalf("remove = %s, want %q", text, tc.want)
			}
			if tc.remote != "local" && len(f.local.requests) != 0 {
				t.Fatal("fell back to this machine")
			}
		})
	}
	f := newToolFixture(t)
	list := map[string]any{"action": "list", "directory": "/projects/repo", "remote_id": "gone"}
	if text, failed := f.call(t, list); !failed || !strings.Contains(text, "not connected") {
		t.Fatalf("list = %s", text)
	}
	list["remote_id"] = "local"
	f.local.inspectErr = errors.New("git failed")
	if text, failed := f.call(t, list); !failed || !strings.Contains(text, "could not list") {
		t.Fatalf("list = %s", text)
	}
	f.local.inspectErr = nil
	execFixtureSQL(t, f.fixture, "DROP TABLE queued_message")
	if text, failed := f.call(t, list); !failed {
		t.Fatalf("list guessed the queue: %s", text)
	}
}

func TestWorktreesToolArguments(t *testing.T) {
	f := newToolFixture(t)
	base := func(change map[string]any) map[string]any {
		args := map[string]any{"action": "remove", "directory": "/projects/repo", "remote_id": "local", "path": testPath}
		for name, value := range change {
			if args[name] = value; value == nil {
				delete(args, name)
			}
		}
		return args
	}
	for want, args := range map[string]map[string]any{
		"action is required":              base(map[string]any{"action": nil}),
		"unknown action":                  base(map[string]any{"action": "prune"}),
		"directory is required":           base(map[string]any{"directory": " "}),
		"directory must be an absolute":   base(map[string]any{"directory": "repo"}),
		"remote_id is required":           base(map[string]any{"remote_id": nil}),
		"path is required":                base(map[string]any{"path": 7}),
		"path must be an absolute path":   base(map[string]any{"path": "../repo"}),
		"unknown argument force for this": base(map[string]any{"force": true}),
		"unknown argument path for this":  base(map[string]any{"action": "list"}),
	} {
		if text, failed := f.call(t, args); !failed || !strings.Contains(text, want) {
			t.Errorf("%v = %s, want %q", args, text, want)
		}
	}
	if len(f.local.requests) != 0 {
		t.Fatal("invalid arguments reached the machine")
	}
}

func TestWorktreesToolHelp(t *testing.T) {
	f := newToolFixture(t)
	text, failed := f.call(t, map[string]any{"action": "help"})
	if failed || !strings.Contains(text, "only when the user asked for it") {
		t.Fatalf("help = %s", text)
	}
	tool := f.m.Tools()[0].Tool
	if _, ok := tool.InputSchema.Properties["force"]; ok || !strings.Contains(tool.Description, "only when the user asked for it") {
		t.Fatalf("tool = %+v", tool)
	}
	for _, guard := range []string{git.GuardMainCheckout, git.GuardNotWorktree, git.GuardUnmanaged, git.GuardMissing, git.GuardLocked, git.GuardDirty, git.GuardSubmodules, git.GuardGitOperation, git.GuardDetachedCommits, git.GuardCallerCheckout, git.GuardSessionBusy, git.GuardSessionWaiting, git.GuardSessionQueued, git.GuardSessionExternal, git.GuardTerminal, git.GuardUnverified} {
		if !strings.Contains(text, `"`+guard+`"`) {
			t.Errorf("help leaves out guard %s", guard)
		}
	}
	if len(New(Deps{}).Tools()) != 0 {
		t.Error("offered the tool without durable state")
	}
}
