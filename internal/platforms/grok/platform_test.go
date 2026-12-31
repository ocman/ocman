package grok

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
)

const managedID = "bc587aa5-f234-4b1e-9d04-3a1f8c2b9e41"

func TestMain(m *testing.M) {
	restore := testutil.IsolateHost()
	code := m.Run()
	restore()
	os.Exit(code)
}

// TestGrokAgentProcess replays the shapes recorded from Grok 2.0.31. It is a
// disposable stdio peer, never a real installed agent.
func TestGrokAgentProcess(t *testing.T) {
	if os.Getenv("OCMAN_GROK_TEST_PROCESS") != "1" {
		return
	}
	mode, signedIn, prompted := os.Args[len(os.Args)-1], false, false
	out := bufio.NewWriter(os.Stdout)
	state := os.Getenv("OCMAN_GROK_TEST_STATE") // files that change what the agent knows about managedID
	is := func(name string) bool {
		_, err := os.Stat(filepath.Join(state, name))
		return state != "" && err == nil
	}
	count := func(name string) {
		if state == "" {
			return
		}
		if f, err := os.OpenFile(filepath.Join(state, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.WriteString(".")
			_ = f.Close()
		}
	}
	// The prompts of managedID, one per line, as every process stores them.
	turns := func() []string {
		data, err := os.ReadFile(filepath.Join(state, "turns"))
		if state == "" || err != nil {
			return nil
		}
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	raw := func(line string) { _, _ = out.WriteString(line + "\n"); _ = out.Flush() }
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				SessionID string `json:"sessionId"`
				MethodID  string `json:"methodId"`
				Prompt    []struct{ Text string }
			} `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &m) != nil {
			os.Exit(1)
		}
		reply := func(result string) { raw(`{"jsonrpc":"2.0","id":` + string(m.ID) + `,"result":` + result + `}`) }
		fail := func(e string) { raw(`{"jsonrpc":"2.0","id":` + string(m.ID) + `,"error":` + e + `}`) }
		update := func(u, meta string) {
			raw(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + m.Params.SessionID + `","update":` + u + `,"_meta":` + meta + `}}`)
		}
		switch m.Method {
		case "initialize":
			auth := map[string]string{"signed-in": `{"id":"cached_token","name":"Cached"},`, "api-key": `{"id":"xai.api_key","name":"Key"},`}[mode]
			reply(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"list":{},"resume":{},"close":{}}},"authMethods":[` + auth + `{"id":"grok.com","name":"Grok Build"}]}`)
		case "authenticate":
			signedIn = m.Params.MethodID != "grok.com"
			reply(`{}`)
		case "session/list":
			count("lists")
			if prompts := turns(); prompts != nil {
				cwd, _ := os.ReadFile(filepath.Join(state, "cwd"))
				reply(fmt.Sprintf(`{"sessions":[{"sessionId":%q,"cwd":%q,"title":"Started in the CLI","updatedAt":"2026-12-30T22:50:%02dZ"}]}`, managedID, cwd, len(prompts)))
				continue
			}
			if is("listed") {
				reply(`{"sessions":[{"sessionId":"` + managedID + `","cwd":"/work","title":"Prompted","updatedAt":"2026-12-30T22:50:00Z"}]}`)
				continue
			}
			if state != "" {
				reply(`{"sessions":[]}`)
				continue
			}
			reply(`{"sessions":[{"sessionId":"held","cwd":"/work","title":"Open elsewhere","updatedAt":"2026-12-30T22:40:00Z"},{"sessionId":"done","cwd":"/work","title":"Echo","updatedAt":"2026-12-30T22:34:00Z"}]}`)
		case "session/new":
			if !signedIn {
				fail(`{"code":-32000,"message":"Authentication required"}`)
				continue
			}
			reply(`{"sessionId":"` + managedID + `"}`)
		case "session/prompt":
			prompted = true
			if prompts := turns(); prompts != nil {
				addTurn(state, m.Params.Prompt[0].Text)
			}
			update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}`, `{"agentTimestampMs":4000}`)
			reply(`{"stopReason":"end_turn"}`)
		case "session/load":
			if !signedIn {
				fail(`{"code":-32000,"message":"Authentication required"}`)
				continue
			}
			if m.Params.SessionID == "held" {
				fail(`{"code":-32600,"message":"Invalid request","data":{"code":"held_by_other_process","heldBy":"other_window"}}`)
				continue
			}
			if m.Params.SessionID == managedID {
				count("loads")
				if is("deleted") {
					fail(`{"code":-32603,"message":"Path not found.","data":{"detail":"No such file or directory (os error 2)","code":"FS_NOT_FOUND"}}`)
					continue
				}
				if is("held") {
					fail(`{"code":-32600,"message":"Invalid request","data":{"code":"held_by_other_process","heldBy":"other_window"}}`)
					continue
				}
				if prompts := turns(); prompts != nil {
					for i, text := range prompts {
						at := fmt.Sprintf(`{"agentTimestampMs":%d}`, 1000*(i+1))
						update(fmt.Sprintf(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":%q},"_meta":{"messageId":"prompt-%d"}}`, text, i), at)
						update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}`, at)
					}
				} else if prompted || is("listed") {
					update(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"hi"},"_meta":{"messageId":"prompt-1"}}`, `{"agentTimestampMs":3000}`)
					update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}`, `{"agentTimestampMs":4000}`)
				}
				reply(`{}`)
				continue
			}
			update(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"first"},"_meta":{"messageId":"prompt-1"}}`, `{"agentTimestampMs":1000}`)
			update(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"second"},"_meta":{"messageId":"prompt-2"}}`, `{"agentTimestampMs":2000}`)
			update(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"thinking"}}`, `{"agentTimestampMs":3000}`)
			update(`{"sessionUpdate":"tool_call","toolCallId":"c1","title":"Execute","kind":"execute","status":"completed","rawInput":{"command":"echo hi"},"content":[{"type":"content","content":{"type":"text","text":"hi"}}]}`, `{"agentTimestampMs":3500}`)
			update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}`, `{"agentTimestampMs":4000}`)
			reply(`{}`)
		default:
			reply(`{}`)
		}
	}
	os.Exit(0)
}

// addTurn stores a turn of managedID in the fake's state.
func addTurn(state, prompt string) {
	f, err := os.OpenFile(filepath.Join(state, "turns"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if _, err := f.WriteString(prompt + "\n"); err != nil {
		panic(err)
	}
}

func testConfig(t *testing.T) Config {
	t.Helper()
	dir := testutil.ShortTempDir(t, "gk-")
	storage, err := state.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	return Config{Root: home, DataDir: dir, State: storage}
}

func fakeGrok(t *testing.T, mode string) *Platform {
	t.Helper()
	return fakeGrokIn(t, testConfig(t), mode)
}

func fakeGrokIn(t *testing.T, cfg Config, mode string) *Platform {
	t.Helper()
	p, err := newPlatform(t.Context(), cfg, os.Args[0], acpexec.Options{
		Command: acpexec.Command{Executable: os.Args[0], Args: []string{"-test.run=TestGrokAgentProcess", "--", mode}},
		Env:     append(os.Environ(), "OCMAN_GROK_TEST_PROCESS=1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

// bindSession records managedID as started by Ocman.
func bindSession(t *testing.T, p *Platform, binding string) {
	t.Helper()
	dir := filepath.Join(p.StateDir, fmt.Sprintf("managed-%x", sha256.Sum256([]byte(p.Root))))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, managedID+".json"), []byte(binding), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestImportsHistoryWithNativeMessageBoundariesAndTimes(t *testing.T) {
	for _, mode := range []string{"signed-in", "api-key"} {
		t.Run(mode, func(t *testing.T) {
			p := fakeGrok(t, mode)
			entries, err := p.HistoryInventory(t.Context())
			if err != nil || len(entries) != 2 {
				t.Fatalf("inventory = %+v, %v", entries, err)
			}
			snapshot, err := p.HistorySnapshot(t.Context(), "done")
			if err != nil {
				t.Fatal(err)
			}
			if len(snapshot.Messages) != 3 {
				t.Fatalf("consecutive prompts were merged: %d messages", len(snapshot.Messages))
			}
			for i, want := range []db.TimeInfo{{Created: 1000}, {Created: 2000}, {Created: 3000, Completed: 4000}} {
				var data db.MessageData
				if err := json.Unmarshal(snapshot.Messages[i].Data, &data); err != nil || *data.Time != want {
					t.Fatalf("message %d time = %+v, %v; want %+v", i, data.Time, err, want)
				}
			}
			if snapshot.Session.TimeCreated != 1000 || snapshot.Session.Title != "Echo" || snapshot.Session.Platform != ID {
				t.Fatalf("session = %+v", snapshot.Session)
			}
		})
	}
}

// A changed GROK_HOME must not redirect a saved connection's history process.
func TestHistoryIsReadFromTheSavedGrokHome(t *testing.T) {
	cfg, bin := testConfig(t), t.TempDir()
	t.Setenv("GROK_HOME", "/elsewhere")
	t.Setenv("PATH", bin)
	testutil.WriteScript(t, filepath.Join(bin, "grok"), `#!/bin/sh
[ "$GROK_HOME" = '`+cfg.Root+`' ] || exit 1
OCMAN_GROK_TEST_PROCESS=1 exec '`+os.Args[0]+`' -test.run=TestGrokAgentProcess -- signed-in
`)
	p, err := NewManaged(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if entries, err := p.HistoryInventory(t.Context()); err != nil || len(entries) != 2 {
		t.Fatalf("inventory = %+v, %v", entries, err)
	}
}

func TestSessionOpenInAnotherGrokIsDeferredWithoutRestartingTheReader(t *testing.T) {
	p := fakeGrok(t, "signed-in")
	if _, err := p.HistorySnapshot(t.Context(), "held"); !errors.Is(err, db.ErrHistoryChanged) || errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("held session = %v, want a deferred read", err)
	}
	if _, err := p.HistorySnapshot(t.Context(), "done"); err != nil {
		t.Fatalf("a held session blocked another one: %v", err)
	}
}

func TestSignedOutGrokReportsHowToSignIn(t *testing.T) {
	_, err := fakeGrok(t, "signed-out").HistoryInventory(t.Context())
	if !errors.Is(err, platforms.ErrHistoryUnavailable) || !strings.Contains(err.Error(), "grok login") {
		t.Fatalf("signed out = %v", err)
	}
}

func TestUsesTheGrokHomeOfTheCLI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GROK_HOME", "")
	if got := DefaultHome(); got != filepath.Join(home, ".grok") {
		t.Fatalf("default home = %q", got)
	}
	t.Setenv("GROK_HOME", "/elsewhere")
	if got := DefaultHome(); got != "/elsewhere" {
		t.Fatalf("GROK_HOME ignored: %q", got)
	}
	cfg := testConfig(t)
	for name, broken := range map[string]Config{
		"relative home": {Root: "relative", DataDir: cfg.DataDir, State: cfg.State},
		"no data dir":   {Root: cfg.Root, State: cfg.State},
		"no state":      {Root: cfg.Root, DataDir: cfg.DataDir},
		"missing home":  {Root: filepath.Join(home, "missing"), DataDir: cfg.DataDir, State: cfg.State},
	} {
		if _, err := NewManaged(t.Context(), broken); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	real := t.TempDir()
	cfg.Root = filepath.Join(home, "link")
	if err := os.Symlink(real, cfg.Root); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	p, err := NewManaged(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	// The source key keeps the configured path, so imported history keeps its
	// identity; bindings follow the directory itself.
	if id, err := p.HistoryIdentity(t.Context()); err != nil || id.SourceKey != cfg.Root || p.Available(t.Context()) {
		t.Fatalf("identity = %+v, %v", id, err)
	}
	if resolved, err := filepath.EvalSymlinks(real); err != nil || p.Root != resolved {
		t.Fatalf("root = %q, want %q", p.Root, resolved)
	}
}

func TestAddsOcmansSkillsToTheGrokHome(t *testing.T) {
	cfg := testConfig(t)
	cfg.Skills = map[string][]byte{"ocman-sessions": []byte("catalog"), "ocman-inbox": []byte("catalog")}
	skill := func(name string) string { return filepath.Join(cfg.Root, "skills", name, "SKILL.md") }
	own := map[string]string{skill("mine"): "my skill", skill("ocman-inbox"): "my inbox"}
	for path, text := range own {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fakeGrokIn(t, cfg, "signed-in")
	if got, err := os.ReadFile(skill("ocman-sessions")); err != nil || !strings.HasPrefix(string(got), "catalog") {
		t.Errorf("catalog skill = %q, %v", got, err)
	}
	for path, want := range own {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("the user's %s = %q, %v", path, got, err)
		}
	}

	// The home is the user's own: only a home that exists gets skills.
	cfg.Root = filepath.Join(cfg.DataDir, "missing")
	if _, err := newPlatform(t.Context(), cfg, os.Args[0], acpexec.Options{}); err == nil {
		t.Error("accepted a missing home")
	}
	if _, err := os.Lstat(cfg.Root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("created the Grok home: %v", err)
	}
}

func TestSkillsThatCannotBeInstalledDoNotDisableGrok(t *testing.T) {
	outside := t.TempDir()
	for name, prepare := range map[string]func(dir string) error{
		"read-only": func(dir string) error { return os.Mkdir(dir, 0o500) },
		"a file":    func(dir string) error { return os.WriteFile(dir, nil, 0o600) },
		"a symlink": func(dir string) error { return os.Symlink(outside, dir) },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig(t)
			cfg.Skills = map[string][]byte{"ocman-sessions": []byte("catalog")}
			if err := prepare(filepath.Join(cfg.Root, "skills")); err != nil {
				t.Fatal(err)
			}
			if entries, err := fakeGrokIn(t, cfg, "signed-in").HistoryInventory(t.Context()); err != nil || len(entries) != 2 {
				t.Fatalf("inventory = %+v, %v", entries, err)
			}
		})
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("wrote through a symlink: %v, %v", entries, err)
	}
}

// Ocman records sessions by their UUID, so it cannot continue any other.
func TestSessionsWithoutAUUIDAreReadOnly(t *testing.T) {
	p, ctx := fakeGrok(t, "signed-in"), t.Context()
	if p.ID() != ID || p.DisplayName() != "Grok" || !p.Available(ctx) {
		t.Fatal("unexpected platform description")
	}
	if life, err := p.SessionLifecycle(ctx, "done"); err != nil || !life.ReadOnly || life.Status != db.StatusDone {
		t.Fatalf("lifecycle = %+v, %v", life, err)
	}
	if access, err := p.SessionAccess(ctx, "done"); err != nil || access != platforms.SessionReadOnly {
		t.Fatalf("access = %v, %v", access, err)
	}
	if row, err := p.SessionIdentityMetadata(ctx, "done"); err != nil || row.Title != "Echo" || row.Directory != "/work" {
		t.Fatalf("metadata = %+v, %v", row, err)
	}
	if err := p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: "done", Message: "hi"}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("send = %v, want unsupported", err)
	}
	if err := p.HistoryCommitted(ctx, "done", &db.HistorySnapshot{}); err != nil {
		t.Fatal(err)
	}
	if p.Current() != nil {
		t.Fatal("reading history started a supervisor")
	}
}

func TestSessionsStartedByOcmanAreWritableBeforeGrokListsThem(t *testing.T) {
	p, ctx := fakeGrok(t, "signed-out"), t.Context()
	if caps := p.Capabilities(); !caps.Composer || !caps.AutoApprove || !caps.ModelCatalog {
		t.Fatalf("capabilities = %+v", caps)
	}
	bindSession(t, p, `{"directory":"/work","created":7}`)
	if row, err := p.SessionIdentityMetadata(ctx, managedID); err != nil || row.ID != managedID || row.Directory != "/work" || row.TimeCreated != 7 {
		t.Fatalf("metadata = %+v, %v", row, err)
	}
	if life, err := p.SessionLifecycle(ctx, managedID); err != nil || life.ReadOnly {
		t.Fatalf("lifecycle = %+v, %v", life, err)
	}
	if !p.SupportsSessionPermissionRules(managedID) {
		t.Fatal("no permission rules for a session Ocman started")
	}
	for _, snapshot := range []*db.HistorySnapshot{nil, {}} {
		if err := p.HistoryCommitted(ctx, managedID, snapshot); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := p.WorktreeRuntimeSessions(ctx)
	// Grok lists its own two without a sign-in.
	if err != nil || len(rows) != 3 || rows[0].ID != managedID || rows[0].Directory != "/work" {
		t.Fatalf("checkout inventory = %+v, %v", rows, err)
	}
	if life, err := p.WorktreeRuntimeLifecycle(ctx, managedID); err != nil || life.Directory != "/work" || life.Status != db.StatusDone {
		t.Fatalf("checkout lifecycle = %+v, %v", life, err)
	}
	if _, err := p.WorktreeRuntimeLifecycle(ctx, "unknown"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("unknown checkout session = %v", err)
	}
}

// An unreadable record or home must never look like an unused checkout.
func TestUnreadableRuntimeStateFailsClosed(t *testing.T) {
	p, ctx := fakeGrok(t, "signed-in"), t.Context()
	bindSession(t, p, `{`)
	check := func(name string) {
		t.Helper()
		if _, err := p.WorktreeRuntimeSessions(ctx); err == nil {
			t.Errorf("%s: checkout inventory succeeded", name)
		}
		if _, err := p.WorktreeRuntimeLifecycle(ctx, managedID); err == nil {
			t.Errorf("%s: checkout lifecycle succeeded", name)
		}
	}
	check("broken record")
	if _, err := p.SessionLifecycle(ctx, managedID); err == nil {
		t.Error("broken record: lifecycle succeeded")
	}
	if _, err := p.SessionIdentityMetadata(ctx, managedID); err == nil {
		t.Error("broken record: metadata succeeded")
	}
	if entries, err := p.HistoryInventory(ctx); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Errorf("broken record: history inventory = %+v, %v", entries, err)
	}
	if err := p.HistoryCommitted(ctx, managedID, &db.HistorySnapshot{}); err == nil {
		t.Error("broken record: history confirmed")
	}
	if err := os.Remove(p.Root); err != nil {
		t.Fatal(err)
	}
	check("missing home")
}

func TestReadingAndSendingTakeTurnsPerSession(t *testing.T) {
	p := fakeGrok(t, "signed-in")
	release, err := p.gate.acquire(t.Context(), "done")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	read, sent := make(chan error, 1), make(chan error, 1)
	go func() { _, err := p.HistorySnapshot(ctx, "done"); read <- err }()
	go func() { sent <- p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: "done"}) }()
	if _, err := p.HistorySnapshot(t.Context(), "held"); !errors.Is(err, db.ErrHistoryChanged) {
		t.Fatalf("another session waited: %v", err)
	}
	select {
	case err := <-read:
		t.Fatalf("read did not wait: %v", err)
	case err := <-sent:
		t.Fatalf("send did not wait: %v", err)
	default:
	}
	cancel()
	if err := errors.Join(<-read, <-sent); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait = %v", err)
	}
	go func() { _, err := p.HistorySnapshot(t.Context(), "done"); read <- err }()
	release()
	if err := <-read; err != nil {
		t.Fatalf("read after release = %v", err)
	}
	if len(p.gate.held) != 0 {
		t.Fatal("gate kept a released session")
	}
}

// Grok has no switch that removes every tool. Read .agents/platforms.md before
// adding a helper here.
func TestToolFreeHelperIsNotOffered(t *testing.T) {
	if _, ok := any((*Platform)(nil)).(platforms.ToolFreeHelper); ok {
		t.Fatal("this platform can't guarantee a helper without tools")
	}
}

func TestInspectionRequiresTheCLIAndTmux(t *testing.T) {
	previous := runVersion
	t.Cleanup(func() { runVersion = previous })
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if got, err := InspectConfiguration(t.Context()); err != nil || got.Ready || !strings.Contains(got.Prerequisites[0].Detail, "not found") {
		t.Fatalf("missing CLI = %+v, %v", got, err)
	}
	testutil.WriteScript(t, filepath.Join(dir, "grok"), "#!/bin/sh\necho 'grok 9.9.9 (test)'\n")
	if got, err := InspectConfiguration(t.Context()); err != nil || got.Ready || !got.Prerequisites[0].OK || !strings.Contains(got.Prerequisites[1].Detail, "Install tmux") {
		t.Fatalf("missing tmux = %+v, %v", got, err)
	}
	testutil.WriteScript(t, filepath.Join(dir, "tmux"), "#!/bin/sh\nexit 0\n")
	if got, err := InspectConfiguration(t.Context()); err != nil || !got.Ready || got.NativeVersion != "9.9.9" {
		t.Fatalf("installed CLI = %+v, %v", got, err)
	}
	p := fakeGrok(t, "signed-in")
	runVersion = func(context.Context, string) ([]byte, error) { return []byte("cursor 1.0"), nil }
	if got, err := p.InspectConnection(t.Context()); err != nil || got.Ready {
		t.Fatalf("another program named grok = %+v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.InspectConnection(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled inspection = %v", err)
	}
}
