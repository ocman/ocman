package copilot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
)

const cliID = "5b0c4f0e-4e5b-4a43-9d0f-0a7f3f3c2a11"

func testConfig(t *testing.T) Config {
	t.Helper()
	dir := testutil.ShortTempDir(t, "cp-")
	storage, err := state.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	return Config{Root: home, DataDir: dir, State: storage}
}

// fakePath puts a fake copilot and tmux on the PATH.
func fakePath(t *testing.T) (cli string) {
	t.Helper()
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	t.Setenv("COPILOT_HOME", "/stale") // the connection's own home must win
	cli = filepath.Join(bin, "copilot")
	testutil.WriteScript(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nexit 0\n")
	testutil.WriteScript(t, cli, `#!/bin/sh
[ "$*" = --version ] && { echo 'GitHub Copilot CLI 1.0.129.'; exit 0; }
[ "$1" = --acp ] || OCMAN_COPILOT_TEST_PROCESS=helper exec '`+os.Args[0]+`' -test.run=TestCopilotHelperProcess -- "$@"
[ "$*" = '--acp --no-auto-update' ] || exit 1
OCMAN_COPILOT_TEST_PROCESS=1 exec '`+os.Args[0]+`' -test.run=TestCopilotAgentProcess
`)
	return cli
}

func newTestPlatform(t *testing.T, cfg Config) *Platform {
	t.Helper()
	p, err := NewManaged(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

// runningPlatform is a platform with a running supervisor, next to a session
// with one turn that was started in the CLI in work.
func runningPlatform(t *testing.T) (p *Platform, work string) {
	t.Helper()
	cli, cfg := fakePath(t), testConfig(t)
	work = t.TempDir()
	writeSession(t, cfg.Root, cliID, "cwd: "+work+"\nname: Started in the CLI\n", cliTurn("one", 1)...)
	p = newTestPlatform(t, cfg)
	p.Slot.Wait() // startup recovery ran before the supervisor was recorded

	socket := filepath.Join(testutil.ShortTempDir(t, "cps-"), "s")
	args := append([]string{"--socket", socket, "--spool", cfg.DataDir, "--repo", cfg.DataDir}, providerCommand().Args(cli, cfg.Root, p.StateDir)...)
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan error, 1)
	go func() { done <- providerCommand().Serve(ctx, args) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("supervisor: %v", err)
		}
	})
	eventually(t, "the supervisor", func() bool {
		a, err := provider.New(t.Context(), socket)
		if err == nil {
			a.Close()
		}
		return err == nil
	})
	identity := sha256.Sum256([]byte(p.Manager.Runtime.Identity()))
	if err := p.State.UpsertManagedProvider(t.Context(), ID, p.Root, state.ManagedInstance{
		RuntimeID: fmt.Sprintf("copilot-test-%x-e2e", identity[:3]), Endpoint: "unix://" + socket, Kind: ocruntime.KindProviderTmux,
	}); err != nil {
		t.Fatal(err)
	}
	return p, work
}

func writeSession(t *testing.T, root, id, workspace string, events ...string) {
	t.Helper()
	dir := sessionDir(root, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, workspaceFile), []byte(workspace), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		appendTo(filepath.Join(dir, eventsFile), events...)
	}
}

func cliTurn(text string, second int64) []string {
	at := time.Unix(second, 0)
	return []string{
		event("user.message", "u"+text, at, map[string]string{"content": text}),
		event("assistant.message", "a"+text, at, map[string]string{"content": "answer to " + text, "model": "gpt-5.6"}),
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// send starts a turn and waits for its end.
func send(t *testing.T, p *Platform, req platforms.SendMessageRequest, want db.SessionStatus) *platforms.SessionLifecycle {
	t.Helper()
	if err := p.SendMessage(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	return settled(t, p, req.SessionID, want)
}

func settled(t *testing.T, p *Platform, id string, want db.SessionStatus) (life *platforms.SessionLifecycle) {
	t.Helper()
	eventually(t, "the end of the turn", func() bool {
		var err error
		life, err = p.SessionLifecycle(t.Context(), id)
		return err == nil && life.Status != db.StatusBusy
	})
	if life.Status != want {
		t.Fatalf("status = %+v, want %s", life, want)
	}
	return life
}

// transcript describes an imported conversation, one line per part.
func transcript(t *testing.T, p *Platform, id string) []string {
	t.Helper()
	snapshot, err := p.HistorySnapshot(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return describe(t, snapshot)
}

func describe(t *testing.T, snapshot *db.HistorySnapshot) (out []string) {
	t.Helper()
	roles := map[string]string{}
	for i, m := range snapshot.Messages {
		var data db.MessageData
		if err := json.Unmarshal(m.Data, &data); err != nil {
			t.Fatal(err)
		}
		roles[m.ID] = strings.TrimPrefix(m.ID, snapshot.Session.ID+":acp:") + " " + data.Role
		if i > 0 && m.TimeCreated <= snapshot.Messages[i-1].TimeCreated {
			t.Errorf("message %s is not later than the one before", m.ID)
		}
	}
	for _, part := range snapshot.Parts {
		var data struct {
			Type, Text, Tool, URL string
			State                 struct {
				Status, Output, Error string
				Input                 map[string]any
			}
		}
		if err := json.Unmarshal(part.Data, &data); err != nil {
			t.Fatal(err)
		}
		line := roles[part.MessageID] + " " + data.Type
		if data.Type == "tool" {
			input, _ := json.Marshal(data.State.Input)
			line += fmt.Sprintf(" %s %s %s", data.Tool, data.State.Status, input)
		}
		out = append(out, strings.TrimSpace(line+" "+data.Text+data.URL+data.State.Output+data.State.Error))
	}
	return out
}

func equal(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// stream collects the events of an open conversation.
type stream struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *stream) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(b)
}

func (s *stream) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func watch(t *testing.T, p *Platform, id string) *stream {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	s, done := new(stream), make(chan struct{})
	go func() { defer close(done); _ = p.ProxyEvents(ctx, id, s, func() {}) }()
	t.Cleanup(func() { cancel(); <-done })
	return s
}

func calls(t *testing.T, p *Platform, method string) (out []string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(p.Root, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(data)) {
		if params, ok := strings.CutPrefix(line, method+" "); ok {
			out = append(out, params)
		}
	}
	return out
}

func create(t *testing.T, p *Platform, dir string) string {
	t.Helper()
	created, err := p.CreateSession(t.Context(), platforms.CreateSessionRequest{Directory: dir})
	if err != nil {
		t.Fatal(err)
	}
	return created.ID
}

func TestRunsASessionFromItsFirstPrompt(t *testing.T) {
	p, work := runningPlatform(t)
	ctx, id := t.Context(), create(t, p, work)

	// Copilot has no record yet. The session is listed, and stays open.
	entries, err := p.HistoryInventory(ctx)
	if err != nil || len(entries) != 2 || !held(p.Root, id) {
		t.Fatalf("inventory = %+v, %v", entries, err)
	}
	if snapshot, err := p.HistorySnapshot(ctx, id); err != nil || !snapshot.Partial || snapshot.Session.Directory != work {
		t.Fatalf("snapshot = %+v, %v", snapshot, err)
	}
	if row, err := p.SessionIdentityMetadata(ctx, id); err != nil || row.Directory != work {
		t.Fatalf("metadata = %+v, %v", row, err)
	}

	events := watch(t, p, id)
	life := send(t, p, platforms.SendMessageRequest{SessionID: id, Message: "hello", Model: "copilot/gpt-5.6", Reasoning: "high",
		Images: []platforms.ImageAttachment{{URL: "data:image/png;base64,aW1n", Mime: "image/png"}}}, db.StatusDone)
	if life.LatestMessageID != id+":acp:1" || life.LatestMessageRole != "assistant" || held(p.Root, id) {
		t.Fatalf("finished turn = %+v", life)
	}
	equal(t, transcript(t, p, id), "0 user text hello", "0 user file data:image/png;base64,aW1n",
		"1 assistant reasoning Let me see.", "1 assistant text Hello world")
	eventually(t, "live events", func() bool { return strings.Contains(events.String(), `"session.idle"`) })
	if strings.Contains(events.String(), ":acp:2") {
		t.Fatalf("live messages differ from the stored ones: %s", events)
	}
	set := calls(t, p, "session/set_config_option")
	if len(set) != 2 || !strings.Contains(set[0], `"gpt-5.6"`) || !strings.Contains(set[1], `"reasoning_effort"`) || !strings.Contains(set[1], `"high"`) {
		t.Fatalf("options = %q", set)
	}
	snapshot, err := p.HistorySnapshot(ctx, id)
	if err != nil || !strings.Contains(string(snapshot.Messages[1].Data), `"modelID":"gpt-5.6"`) {
		t.Fatalf("snapshot = %+v, %v", snapshot, err)
	}
	if err := p.HistoryCommitted(ctx, id, snapshot); err != nil {
		t.Fatal(err)
	}

	send(t, p, platforms.SendMessageRequest{SessionID: id, Message: "again"}, db.StatusDone)
	if got := transcript(t, p, id); len(got) != 7 || got[4] != "2 user text again" || got[6] != "3 assistant text Hello world" {
		t.Fatalf("second turn = %q", got)
	}
	if n := len(calls(t, p, "session/load")); n != 1 {
		t.Fatalf("%d loads for two turns", n)
	}
}

func TestAsksBeforeATool(t *testing.T) {
	for reply, want := range map[string][]string{
		"once": {"0 user text tools", "1 assistant text Let me run it.", `1 assistant tool bash completed {"command":"touch a"} done`, "1 assistant text All done."},
		"reject": {"0 user text tools", "1 assistant text Let me run it.",
			`1 assistant tool bash error {"command":"touch a"} The user rejected this tool call.`},
	} {
		t.Run(reply, func(t *testing.T) {
			p, work := runningPlatform(t)
			ctx, id := t.Context(), create(t, p, work)
			events := watch(t, p, id)
			if err := p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: id, Message: "tools"}); err != nil {
				t.Fatal(err)
			}
			var asked []platforms.LivePrompt
			eventually(t, "the question", func() bool {
				var err error
				asked, err = p.RefreshPermissions(ctx, id)
				return err == nil && len(asked) == 1
			})
			if raw, _ := json.Marshal(asked[0]); !strings.Contains(string(raw), "touch a") {
				t.Fatalf("question = %s", raw)
			}
			// A part of a running turn is not imported.
			if _, err := p.HistorySnapshot(ctx, id); !errors.Is(err, db.ErrHistoryChanged) {
				t.Fatalf("snapshot during a turn = %v", err)
			}
			permission, _ := asked[0]["id"].(string)
			if err := p.RespondPermission(ctx, platforms.RespondPermissionRequest{SessionID: id, PermissionID: permission, Reply: reply}); err != nil {
				t.Fatal(err)
			}
			settled(t, p, id, db.StatusDone)
			equal(t, transcript(t, p, id), want...)
			eventually(t, "live events", func() bool { return strings.Contains(events.String(), `"session.idle"`) })
			if strings.Contains(events.String(), "subagent t") {
				t.Fatalf("shown as part of the conversation: %s", events)
			}
		})
	}
}

func TestStopsATurn(t *testing.T) {
	p, work := runningPlatform(t)
	id := create(t, p, work)
	events := watch(t, p, id)
	if err := p.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "wait"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the answer", func() bool { return strings.Contains(events.String(), "half an ans") })
	if err := p.Abort(t.Context(), platforms.AbortRequest{SessionID: id}); err != nil {
		t.Fatal(err)
	}
	settled(t, p, id, db.StatusInterrupted)
	equal(t, transcript(t, p, id), "0 user text wait")
}

func TestShowsWhyATurnFailed(t *testing.T) {
	p, work := runningPlatform(t)
	id := create(t, p, work)
	events := watch(t, p, id)
	send(t, p, platforms.SendMessageRequest{SessionID: id, Message: "fail"}, db.StatusError)
	eventually(t, "the reason", func() bool {
		return strings.Contains(events.String(), "session.error") && strings.Contains(events.String(), "You have no quota left.")
	})
	equal(t, transcript(t, p, id), "0 user text fail")
	// Copilot answers it without a record, so the failure stays the last one there.
	send(t, p, platforms.SendMessageRequest{SessionID: id, Message: "/usage"}, db.StatusDone)
	if n := strings.Count(events.String(), "You have no quota left."); n != 1 {
		t.Fatalf("the reason was shown %d times", n)
	}
	send(t, p, platforms.SendMessageRequest{SessionID: id, Message: "hello"}, db.StatusDone)
}

func TestACommandCopilotAnswersItselfKeepsANewSession(t *testing.T) {
	p, work := runningPlatform(t)
	id := create(t, p, work)
	send(t, p, platforms.SendMessageRequest{SessionID: id, Message: "/usage"}, db.StatusDone)
	send(t, p, platforms.SendMessageRequest{SessionID: id, Message: "hello"}, db.StatusDone)
	if got := transcript(t, p, id); len(got) != 3 || len(calls(t, p, "session/load")) != 0 {
		t.Fatalf("transcript = %q", got)
	}
}

func checkManaged(t *testing.T, p *Platform, want bool) {
	t.Helper()
	managed, err := p.Managed(cliID)
	rows, rowsErr := p.ManagedSessions(t.Context())
	if err := errors.Join(err, rowsErr); err != nil || managed != want || (len(rows) != 0) != want {
		t.Fatalf("managed = %v, records = %+v, %v; want managed = %v", managed, rows, err, want)
	}
}

func TestTheFirstMessageContinuesACLISession(t *testing.T) {
	p, work := runningPlatform(t)
	ctx := t.Context()

	// Opening the session claims nothing.
	if life, err := p.SessionLifecycle(ctx, cliID); err != nil || life.ReadOnly || !life.External {
		t.Fatalf("lifecycle = %+v, %v", life, err)
	}
	if access, err := p.SessionAccess(ctx, cliID); err != nil || access != platforms.SessionWritable {
		t.Fatalf("access = %v, %v", access, err)
	}
	equal(t, transcript(t, p, cliID), "0 user text one", "1 assistant text answer to one")
	events := watch(t, p, cliID)
	checkManaged(t, p, false)

	// Only the user may continue it, not an agent or a routine.
	err := p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: cliID, Message: "refused", Automatic: true})
	if !errors.Is(err, platforms.ErrUserMustContinue) {
		t.Fatalf("automatic message = %v", err)
	}
	checkManaged(t, p, false)

	// Copilot would let two programs write to one session.
	release := hold(sessionDir(p.Root, cliID))
	err = p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: cliID, Message: "refused"})
	if !errors.Is(err, platforms.ErrBusy) || !strings.Contains(err.Error(), "open in another GitHub Copilot program") {
		t.Fatalf("send to an open session = %v", err)
	}
	if _, err := p.HistorySnapshot(ctx, cliID); err != nil {
		t.Fatalf("an open CLI session is not imported: %v", err)
	}
	release()
	checkManaged(t, p, false)

	// One that opens it while Ocman does counts too.
	intruder := filepath.Join(p.Root, "intruder")
	appendTo(intruder, "")
	err = p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: cliID, Message: "refused"})
	if !errors.Is(err, platforms.ErrBusy) || len(calls(t, p, "session/prompt")) != 0 || len(calls(t, p, "session/close")) != 1 {
		t.Fatalf("send to a session opened meanwhile = %v", err)
	}
	for _, path := range []string{intruder, filepath.Join(sessionDir(p.Root, cliID), "inuse.1.lock"), filepath.Join(p.Root, "calls")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	checkManaged(t, p, false)

	// Also while Ocman sets the model. The refused message claims nothing.
	late := filepath.Join(p.Root, "late-intruder")
	appendTo(late, "")
	err = p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: cliID, Message: "refused", Model: "copilot/gpt-5.6"})
	if !errors.Is(err, platforms.ErrBusy) || len(calls(t, p, "session/set_config_option")) != 1 || len(calls(t, p, "session/prompt")) != 0 {
		t.Fatalf("send to a session opened during the model change = %v", err)
	}
	for _, path := range []string{late, filepath.Join(sessionDir(p.Root, cliID), "inuse.1.lock"), filepath.Join(p.Root, "calls")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	checkManaged(t, p, false)
	err = p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: cliID, Message: "refused", Automatic: true})
	if !errors.Is(err, platforms.ErrUserMustContinue) {
		t.Fatalf("automatic message after a refused one = %v", err)
	}

	life := send(t, p, platforms.SendMessageRequest{SessionID: cliID, Message: "two"}, db.StatusDone)
	if life.LatestMessageID != cliID+":acp:3" || life.External {
		t.Fatalf("claimed turn = %+v", life)
	}
	checkManaged(t, p, true)
	if row, err := p.WorktreeRuntimeLifecycle(ctx, cliID); err != nil || row.Directory != work {
		t.Fatalf("checkout = %+v, %v", row, err)
	}
	eventually(t, "live events", func() bool { return strings.Contains(events.String(), cliID+":acp:3") })
	if load := calls(t, p, "session/load"); len(load) != 1 || !strings.Contains(load[0], work) {
		t.Fatalf("loads = %q", load)
	}

	// The user continues in the CLI, which ocman imports, and comes back.
	appendTo(filepath.Join(sessionDir(p.Root, cliID), eventsFile), cliTurn("three", time.Now().Unix()+1)...)
	if got := transcript(t, p, cliID); got[len(got)-1] != "5 assistant text answer to three" {
		t.Fatalf("imported %q", got)
	}
	if life := send(t, p, platforms.SendMessageRequest{SessionID: cliID, Message: "four"}, db.StatusDone); life.LatestMessageID != cliID+":acp:7" {
		t.Fatalf("turn after the CLI = %+v", life)
	}
}

func TestACLISessionThatCannotBeOpenedIsNotClaimed(t *testing.T) {
	for name, test := range map[string]struct {
		id      string
		prepare func(p *Platform, work string) error
		want    string
	}{
		"deleted":        {cliID, func(p *Platform, _ string) error { return os.RemoveAll(sessionDir(p.Root, cliID)) }, "no longer exists in GitHub Copilot"},
		"unknown":        {uuid.NewString(), func(*Platform, string) error { return nil }, "no longer exists in GitHub Copilot"},
		"directory gone": {cliID, func(_ *Platform, work string) error { return os.Remove(work) }, "is not available"},
	} {
		t.Run(name, func(t *testing.T) {
			p, work := runningPlatform(t)
			if err := test.prepare(p, work); err != nil {
				t.Fatal(err)
			}
			err := p.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: test.id, Message: "two"})
			var refused *platforms.UpstreamError
			if !errors.As(err, &refused) || !strings.Contains(refused.Message, test.want) {
				t.Fatalf("send = %v, want %q", err, test.want)
			}
			checkManaged(t, p, false)
		})
	}
}

func TestListsModelsWithTheirReasoningLevels(t *testing.T) {
	fakePath(t)
	p := newTestPlatform(t, testConfig(t))
	list := func() (out []string) {
		t.Helper()
		catalog, err := p.LiveDirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range catalog.Models.Models {
			out = append(out, fmt.Sprintf("%s/%s %q %v %v %v", m.Provider, m.Model, m.Description, m.IsAvailable, m.IsProviderDefault, m.Reasoning))
		}
		return out
	}
	want := []string{`copilot/auto "Let Copilot pick the best model" true true []`, `copilot/gpt-5.6 "" true false [low high]`,
		`copilot/off "" false false []`, `copilot/Loc/own "" true false []`}
	equal(t, list(), want...)
	// Copilot leaves the directory of the session that listed them.
	if left, err := os.ReadDir(sessionsDir(p.Root)); err != nil || len(left) != 0 {
		t.Fatalf("left %v, %v", left, err)
	}
	if err := os.WriteFile(filepath.Join(p.Root, "signed-out"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	equal(t, list(), want...) // from the cache
	p.RefreshModelCatalog()
	if _, err := p.LiveDirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{}); err == nil || !strings.Contains(err.Error(), "copilot login") {
		t.Fatalf("signed out = %v", err)
	}
}

func TestOnlyAnUnusedSessionDirectoryIsRemoved(t *testing.T) {
	root := t.TempDir()
	writeSession(t, root, cliID, "cwd: /work\n", cliTurn("one", 1)...)
	removeUnused(root, cliID)
	removeUnused(root, "..")
	if _, err := os.Stat(filepath.Join(sessionDir(root, cliID), eventsFile)); err != nil {
		t.Fatal(err)
	}
}

func TestResolvingAModelTwiceKeepsIt(t *testing.T) {
	c, ctx := newModelCatalog(""), t.Context()
	for _, test := range [][3]string{
		{"gpt-5.6", "", "copilot/gpt-5.6"}, {"copilot/gpt-5.6", "high", "copilot/gpt-5.6#high"}, {"copilot/Loc/own", "", "copilot/Loc/own"}, {"", "", ""},
	} {
		got, err := c.ResolveModel(ctx, "", test[0], test[1])
		again, againErr := c.ResolveModel(ctx, "", got, "")
		if err := errors.Join(err, againErr); err != nil || got != test[2] || again != got {
			t.Errorf("%q %q = %q, then %q, %v", test[0], test[1], got, again, err)
		}
	}
	if _, err := c.ResolveModel(ctx, "", "", "high"); !errors.Is(err, platforms.ErrUnsupported) {
		t.Errorf("a level without a model = %v", err)
	}
	if got := modelOptions("copilot/Loc/own"); len(got) != 1 || got[0].value != "Loc/own" {
		t.Errorf("options = %+v", got)
	}
}

// acpError is what Copilot refuses a request with.
type acpError = acp.RequestError

func bindingDir(p *Platform) string {
	return filepath.Join(p.StateDir, fmt.Sprintf("managed-%x", sha256.Sum256([]byte(p.Root))))
}

func TestAModelChangeTellsWhetherItStoppedHalfway(t *testing.T) {
	cli, cfg := fakePath(t), testConfig(t)
	for ref, halfway := range map[string]bool{"copilot/unknown": false, "copilot/gpt-5.6#unknown": true} {
		err := withoutPrompt(t.Context(), cli, cfg.Root, cfg.Root, func(c *acpexec.Client, created acp.NewSessionResponse) error {
			return configure(t.Context(), c, string(created.SessionId), ref)
		})
		var partial *acpbackend.PartialConfigError
		if errorCode(err) == 0 || errors.As(err, &partial) != halfway {
			t.Errorf("%s = %v, halfway %v", ref, err, partial != nil)
		}
	}
}

// The CLI can be replaced after the connection check.
func TestAnOlderCopilotIsNotUsed(t *testing.T) {
	p, _ := runningPlatform(t)
	ctx := t.Context()
	for version, want := range map[string]string{"1.0.80": "copilot 1.0.80 is too old", "": "unknown version"} {
		if err := os.WriteFile(filepath.Join(p.Root, "version"), []byte(version), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := p.catalog.DirectoryCatalog(ctx, p.CLI); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("models of version %q: %v", version, err)
		}
		if err := p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: cliID, Message: "two"}); err == nil {
			t.Errorf("version %q got a message", version)
		}
	}
	checkManaged(t, p, false)
	if got := append(calls(t, p, "session/new"), calls(t, p, "session/load")...); len(got) != 0 {
		t.Fatalf("an older Copilot was used: %q", got)
	}
}

func TestAHalfAppliedModelChangeNeedsAModelThatResolves(t *testing.T) {
	p, work := runningPlatform(t)
	id := create(t, p, work)
	if err := p.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "one", Model: "copilot/gpt-5.6", Reasoning: "unknown"}); err == nil {
		t.Fatal("an unknown level was accepted")
	}
	settled(t, p, id, db.StatusError)
	for _, model := range []string{"", "copilot/", "copilot/copilot/"} {
		if err := p.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "refused", Model: model}); err == nil || !strings.Contains(err.Error(), "choose a model") {
			t.Errorf("message with model %q = %v", model, err)
		}
	}
	if sent := calls(t, p, "session/prompt"); len(sent) != 0 {
		t.Fatalf("prompts = %q", sent)
	}
	send(t, p, platforms.SendMessageRequest{SessionID: id, Message: "two", Model: "copilot/gpt-5.6"}, db.StatusDone)
}
