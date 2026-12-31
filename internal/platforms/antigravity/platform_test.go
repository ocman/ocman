package antigravity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
)

const (
	managedID    = "bc587aa5-f234-4b1e-9d04-3a1f8c2b9e41"
	standaloneID = "63fabe9b-8151-48fe-bd10-5d7fdcd78d2a"
)

func TestMain(m *testing.M) {
	restore := testutil.IsolateHost()
	newACPHistoryReader = nil
	code := m.Run()
	restore()
	os.Exit(code)
}

func newTestPlatform(t *testing.T) (*Platform, string) {
	t.Helper()
	root := testutil.ShortTempDir(t, "agp-")
	storage, err := state.Open(filepath.Join(root, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	external := filepath.Join(root, "external")
	p, err := NewManaged(t.Context(), Config{Root: external, DataDir: root, State: storage})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p, external
}

func seedConversation(t *testing.T, root, id, title string) {
	t.Helper()
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	c, err := sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Exec(`CREATE TABLE IF NOT EXISTS conversation_summaries (
		conversation_id TEXT PRIMARY KEY, title TEXT NOT NULL, preview TEXT NOT NULL,
		last_modified_time DATETIME NOT NULL, workspace_uris TEXT NOT NULL,
		parent_conversation_id TEXT NOT NULL, last_user_input_time DATETIME NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(`INSERT INTO conversation_summaries VALUES (?, ?, '', '2026-12-08T15:46:28Z', '["file:///workspace"]', '', '2026-12-08T15:46:28Z')`, id, title); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "transcript.jsonl"), []byte(`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-08T15:46:28Z","content":"Hello"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func bindTestConversation(t *testing.T, p *Platform) {
	t.Helper()
	dir := filepath.Join(p.runtime.StateDir, fmt.Sprintf("managed-%x", sha256.Sum256([]byte(p.runtime.Root))))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, managedID+".json"), []byte(`{"directory":"/workspace","created":1}`), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLiveDirectoryCatalog(t *testing.T) {
	ro, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if ro.Capabilities().ModelCatalog {
		t.Fatal("read-only platform advertised ModelCatalog")
	}
	roCat, err := ro.LiveDirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{})
	if err != nil || roCat == nil || roCat.LiveConnection || roCat.Models == nil || len(roCat.Models.Models) != 0 {
		t.Fatalf("read-only catalog = %+v, %v", roCat, err)
	}

	p, _ := newTestPlatform(t)
	if !p.Capabilities().ModelCatalog {
		t.Fatal("managed platform did not advertise ModelCatalog")
	}
	cli := filepath.Join(t.TempDir(), "fake-agy")
	testutil.WriteScript(t, cli, "#!/bin/sh\n[ \"$1\" = models ] || exit 2\nprintf 'gemini-4-neon-high  Gemini 4 Neon (High)\\n'\n")
	p.runtime.CLI = cli

	cat, err := p.LiveDirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{Directory: "/workspace"})
	if err != nil || cat == nil || !cat.LiveConnection || cat.Models == nil || !cat.Models.HasProviders || len(cat.Models.Models) != 2 {
		t.Fatalf("managed catalog = %+v, %v", cat, err)
	}
	if cat.Models.Models[0].Provider != "antigravity" || cat.Models.Models[0].Model != "gemini-4-neon" || cat.Models.Models[0].ModelName != "Gemini 4 Neon" ||
		!slices.Equal(cat.Models.Models[0].Reasoning, []string{"high"}) || !cat.Models.Models[1].Hidden {
		t.Fatalf("model = %+v", cat.Models.Models[0])
	}
	if p.Current() != nil {
		t.Fatal("LiveDirectoryCatalog launched a supervisor")
	}
}

func TestPreUpgradeSupervisorIdentityIsNotCurrent(t *testing.T) {
	p, _ := newTestPlatform(t)
	hashOf := func(version string) string {
		sum := sha256.Sum256([]byte(p.runtime.CLI + "\x00" + p.runtime.Root + "\x00" + version))
		return fmt.Sprintf("ocman-antigravity-%x-root", sum[:3])
	}
	if p.runtime.Manager.Runtime.Current(&ocruntime.Instance{ID: hashOf("2")}) {
		t.Fatal("pre-upgrade supervisor identity was treated as current")
	}
	if !p.runtime.Manager.Runtime.Current(&ocruntime.Instance{ID: hashOf(supervisorIdentity + "\x00")}) {
		t.Fatal("current supervisor identity was rejected")
	}
}

func TestManagedHistoryKeepsStandaloneSessionsReadOnly(t *testing.T) {
	p, external := newTestPlatform(t)
	if !p.Capabilities().AutoApprove {
		t.Fatal("managed Antigravity must offer Ocman's auto-approve")
	}
	ctx := t.Context()
	before, err := p.HistoryIdentity(ctx)
	if err != nil || before.Platform != ID || before.SourceKey == "" {
		t.Fatalf("identity: %+v, %v", before, err)
	}
	if entries, err := p.HistoryInventory(ctx); err != nil || len(entries) != 0 {
		t.Fatalf("fresh inventory: %+v, %v", entries, err)
	}
	seedConversation(t, external, standaloneID, "Standalone")
	seedConversation(t, external, managedID, "External copy")
	seedConversation(t, p.runtime.Root, managedID, "Managed")
	bindTestConversation(t, p)
	entries, err := p.HistoryInventory(ctx)
	if err != nil || len(entries) != 2 || entries[0].ID != managedID || entries[1].ID != standaloneID {
		t.Fatalf("inventory: %+v, %v", entries, err)
	}
	for _, tc := range []struct {
		id, title string
		readOnly  bool
	}{{managedID, "Managed", false}, {standaloneID, "Standalone", true}} {
		meta, err := p.SessionIdentityMetadata(ctx, tc.id)
		if err != nil || meta.Title != tc.title {
			t.Fatalf("metadata: %+v, %v", meta, err)
		}
		life, err := p.SessionLifecycle(ctx, tc.id)
		if err != nil || life.ReadOnly != tc.readOnly || life.LatestMessageRole != "user" {
			t.Fatalf("lifecycle: %+v, %v", life, err)
		}
		if got := p.SupportsSessionPermissionRules(tc.id); got == tc.readOnly {
			t.Fatalf("permission rules support for %s: %v", tc.title, got)
		}
	}
	if err := p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: standaloneID, Message: "do not send"}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("external send: %v", err)
	}
	if err := p.SetPermissionRules(ctx, platforms.SetPermissionRulesRequest{SessionID: standaloneID}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("external rules: %v", err)
	}
	rules := []platforms.PermissionRule{{Permission: "bash", Pattern: "*", Action: "deny"}}
	if err := p.SetPermissionRules(ctx, platforms.SetPermissionRulesRequest{SessionID: managedID, Rules: rules}); err != nil {
		t.Fatal(err)
	}
	if got, err := p.PermissionRules(ctx, managedID); err != nil || !slices.Equal(got, rules) {
		t.Fatalf("rules: %+v, %v", got, err)
	}
	after, err := p.HistoryIdentity(ctx)
	if err != nil || before != after || p.Current() != nil {
		t.Fatalf("history changed identity or launched execution: %+v, %v", after, err)
	}
}

func TestStandalonePlatformDoesNotOfferExecution(t *testing.T) {
	root := filepath.Join(t.TempDir(), "standalone")
	t.Setenv("OCMAN_ANTIGRAVITY_DATA_DIR", root)
	p, err := New(DefaultDataDir())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx := t.Context()
	if p.ID() != ID || p.DisplayName() != "Antigravity" || p.Available(ctx) || p.Capabilities().Composer || p.Capabilities().AutoApprove {
		t.Fatal("an absent standalone store must not be available or runnable")
	}
	seedConversation(t, root, standaloneID, "Standalone")
	if !p.Available(ctx) || p.RuntimeAvailable() {
		t.Fatal("standalone history should be available without a runtime")
	}
	if rows, err := p.HistoryInventory(ctx); err != nil || len(rows) != 1 || rows[0].ID != standaloneID {
		t.Fatalf("standalone inventory: %+v %v", rows, err)
	}
	if rows, err := p.Sessions(ctx, "", 0); err != nil || len(rows) != 0 {
		t.Fatalf("standalone runtime inventory: %+v %v", rows, err)
	}
	perms, permErr := p.ListPermissions(ctx, standaloneID)
	questions, questionErr := p.ListQuestions(ctx, standaloneID)
	refreshed, refreshErr := p.RefreshPermissions(ctx, standaloneID)
	if perms != nil || questions != nil || refreshed != nil || permErr != nil || questionErr != nil || refreshErr != nil ||
		p.LiveStatus(standaloneID) != nil || p.ReplyOutcomes(ctx, standaloneID) {
		t.Fatal("standalone session reported a live interaction")
	}
	for _, err := range []error{
		p.Abort(ctx, platforms.AbortRequest{SessionID: standaloneID}),
		p.HistoryCommitted(ctx, standaloneID, &db.HistorySnapshot{}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	_, runtimeErr := p.EnsureRuntime(ctx, "/workspace")
	_, createErr := p.CreateSession(ctx, platforms.CreateSessionRequest{Directory: "/workspace"})
	_, forkErr := p.ForkSession(ctx, platforms.ForkSessionRequest{})
	_, rulesErr := p.PermissionRules(ctx, standaloneID)
	for _, err := range []error{runtimeErr, createErr, forkErr, rulesErr, p.WatchEvents(ctx),
		p.ExecuteCommand(ctx, platforms.ExecuteCommandRequest{}), p.RunShell(ctx, platforms.RunShellRequest{}),
		p.RenameSession(ctx, platforms.RenameSessionRequest{}), p.Compact(ctx, platforms.CompactRequest{}),
		p.MoveSession(ctx, platforms.MoveSessionRequest{}),
	} {
		if !errors.Is(err, platforms.ErrUnsupported) {
			t.Fatalf("standalone operation should be unsupported: %v", err)
		}
	}
	for _, err := range []error{p.RespondPermission(ctx, platforms.RespondPermissionRequest{}), p.RespondQuestion(ctx, platforms.RespondQuestionRequest{}), p.RejectQuestion(ctx, platforms.RejectQuestionRequest{})} {
		if !errors.Is(err, platforms.ErrNotFound) {
			t.Fatalf("unexpected result for a missing prompt: %v", err)
		}
	}
	streamCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if err := p.ProxyEvents(streamCtx, standaloneID, io.Discard, func() {}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected event stream result: %v", err)
	}
}

func TestAttachedSupervisorKeepsLiveOperationsScoped(t *testing.T) {
	p, _ := newTestPlatform(t)
	if _, err := p.Account(t.Context()); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("account without a supervisor = %v", err)
	}
	bindTestConversation(t, p)
	ctx := t.Context()
	watched := make(chan struct{}, 1)
	// Model and effort of each forwarded create and send, as "model|reasoning".
	forwarded := make(chan string, 8)
	listen, err := net.Listen("unix", filepath.Join(testutil.ShortTempDir(t, "ags-"), "s"))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var data any
		switch r.Method + " " + r.URL.Path {
		case "GET /hello":
			data = providerprotocol.Hello{ProtocolVersion: providerprotocol.CurrentVersion, PlatformID: ID, CLIVersion: "test", Capabilities: providerprotocol.Capabilities{Capabilities: p.Capabilities(), HistoryConfirm: true, Account: true}}
		case "GET /account":
			data = providerprotocol.Account{RateLimits: []providerprotocol.RateLimit{{Name: "weekly", Utilization: .3}}}
		case "GET /sessions":
			data = []db.Session{{ID: managedID, Directory: "/workspace", TimeUpdated: 12}}
		case "GET /sessions/" + managedID + "/lifecycle":
			data = platforms.SessionLifecycle{Status: db.StatusBusy}
		case "GET /permissions", "GET /questions":
			data = []platforms.LivePrompt{}
		case "GET /events":
			w.Header().Set("Content-Type", "text/event-stream")
			if r.URL.Query().Get("consumer") == "headless" {
				select {
				case watched <- struct{}{}:
				default:
				}
				return
			}
			_, _ = io.WriteString(w, "id: 1\ndata: {\"type\":\"session.status\",\"properties\":{\"sessionID\":\""+managedID+"\",\"status\":{\"type\":\"busy\"}}}\n\n")
			return
		case "POST /sessions/" + managedID + "/history-confirmed", "POST /sessions/" + managedID + "/abort", "POST /permissions/p/reply", "POST /questions/q/reply", "POST /questions/q/reject":
			w.WriteHeader(http.StatusNoContent)
			return
		case "POST /sessions":
			var req platforms.CreateSessionRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Creation != nil {
				forwarded <- req.Creation.Model + "|" + req.Creation.Reasoning
			}
			data = platforms.CreateSessionResponse{ID: managedID}
		case "POST /sessions/" + managedID + "/send":
			var req platforms.SendMessageRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Message != "Continue" {
				http.Error(w, "unexpected send", http.StatusBadRequest)
				return
			}
			forwarded <- req.Model + "|" + req.Reasoning
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(data)
	})}
	go func() { _ = server.Serve(listen) }()
	t.Cleanup(func() { _ = server.Close() })
	endpoint := "unix://" + listen.Addr().String()
	identity := sha256.Sum256([]byte(p.runtime.Manager.Runtime.Identity()))
	if err := p.runtime.Manager.State.UpsertManagedProvider(ctx, ID, p.runtime.Root, state.ManagedInstance{
		RuntimeID: fmt.Sprintf("antigravity-test-%x-existing", identity[:3]), Endpoint: endpoint, Kind: ocruntime.KindProviderTmux,
	}); err != nil {
		t.Fatal(err)
	}
	if result, err := p.EnsureRuntime(ctx, "/workspace"); err != nil || result.Endpoint != endpoint || result.RepoRoot != "/workspace" || result.Launched {
		t.Fatalf("ensure existing supervisor: %+v %v", result, err)
	}
	if account, err := p.Account(ctx); err != nil || len(account.RateLimits) != 1 {
		t.Fatalf("account: %+v %v", account, err)
	}
	if created, err := p.CreateSession(ctx, platforms.CreateSessionRequest{Directory: "/workspace"}); err != nil || created.ID != managedID {
		t.Fatalf("create session: %+v %v", created, err)
	}
	if err := p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: managedID, Message: "Continue"}); err != nil {
		t.Fatal(err)
	}
	if got := <-forwarded; got != "|" {
		t.Fatalf("plain send forwarded %q", got)
	}

	// Efforts resolve to agy's per-effort IDs before reaching the supervisor.
	agy := filepath.Join(t.TempDir(), "fake-agy")
	testutil.WriteScript(t, agy, "#!/bin/sh\nprintf 'gemini-4-neon-low\\tGemini 4 Neon (Low)\\ngemini-4-neon-high\\tGemini 4 Neon (High)\\n'\n")
	p.runtime.CLI = agy
	if _, err := p.CreateSession(ctx, platforms.CreateSessionRequest{Directory: "/workspace",
		Creation: &platforms.CreationIdentity{Model: "antigravity/gemini-4-neon", Reasoning: "high"}}); err != nil {
		t.Fatal(err)
	}
	if got := <-forwarded; got != "gemini-4-neon-high|" {
		t.Fatalf("create forwarded %q", got)
	}
	if err := p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: managedID, Message: "Continue",
		Model: "antigravity/gemini-4-neon", Reasoning: "low"}); err != nil {
		t.Fatal(err)
	}
	if got := <-forwarded; got != "gemini-4-neon-low|" {
		t.Fatalf("send forwarded %q", got)
	}
	if err := p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: managedID, Message: "Continue",
		Model: "antigravity/gemini-4-neon", Reasoning: "xhigh"}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("unoffered effort = %v", err)
	}
	if _, err := p.CreateSession(ctx, platforms.CreateSessionRequest{Directory: "/workspace",
		Creation: &platforms.CreationIdentity{Model: "antigravity/gemini-4-neon", Reasoning: "xhigh"}}); !errors.Is(err, platforms.ErrCreationRejected) {
		t.Fatalf("unoffered creation effort = %v", err)
	}
	p.SetEventHandler(func(providerprotocol.Event) {})
	p.SetSessionEventSink(platforms.SessionEventSink{})
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	watchDone := make(chan error, 1)
	go func() { watchDone <- p.WatchEvents(watchCtx) }()
	select {
	case <-watched:
	case <-time.After(5 * time.Second):
		t.Fatal("headless watcher did not connect")
	}
	if _, err := p.runtime.Attach(ctx, endpoint, false, true); err != nil {
		t.Fatal(err)
	}
	if rows, err := p.Sessions(ctx, "/workspace", 12); err != nil || len(rows) != 1 {
		t.Fatalf("runtime inventory: %+v %v", rows, err)
	}
	if rows, err := p.Sessions(ctx, "/other", 0); err != nil || len(rows) != 0 {
		t.Fatalf("unrelated inventory: %+v %v", rows, err)
	}
	if life, err := p.SessionLifecycle(ctx, managedID); err != nil || life.Status != db.StatusBusy {
		t.Fatalf("live lifecycle: %+v %v", life, err)
	}
	rows := []db.Session{{ID: standaloneID}, {ID: managedID}}
	if err := p.EnrichStoredSessions(ctx, rows, nil); err != nil || rows[0].LiveConnection || !rows[1].LiveConnection {
		t.Fatalf("live connections: %+v %v", rows, err)
	}
	if err := p.ProxyEvents(ctx, managedID, io.Discard, func() {}); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{p.Abort(ctx, platforms.AbortRequest{SessionID: managedID}), p.RespondPermission(ctx, platforms.RespondPermissionRequest{PermissionID: "p", Reply: "once"}), p.RespondQuestion(ctx, platforms.RespondQuestionRequest{RequestID: "q"}), p.RejectQuestion(ctx, platforms.RejectQuestionRequest{RequestID: "q"}), p.HistoryCommitted(ctx, managedID, &db.HistorySnapshot{})} {
		if err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	if err := <-watchDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("watch shutdown: %v", err)
	}
}

// A managed Antigravity runtime accepts a platform switch as a direct text
// handoff: it has no prompt queue to hold the switch and cannot restart an
// interrupted turn. A read-only platform cannot receive one.
func TestHandoffCapabilities(t *testing.T) {
	ro, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if got := ro.Capabilities().Handoff; got.Supported {
		t.Fatalf("read-only handoff = %+v", got)
	}
	p, _ := newTestPlatform(t)
	got := p.Capabilities().Handoff
	if !got.Supported || !got.DeltaHistory || got.QueueSwitch || got.InterruptRestart || got.MaxHistoryBytes <= 0 {
		t.Fatalf("managed handoff = %+v", got)
	}
}
