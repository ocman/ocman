package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

func reader(t *testing.T) *historyReader {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &historyReader{home: root, root: root, stateDir: t.TempDir()}
}

func (r *historyReader) read(t *testing.T, id string) (*db.HistorySnapshot, []string) {
	t.Helper()
	snapshot, err := r.HistorySnapshot(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot, describe(t, snapshot)
}

func with(line string, key string, value any) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		panic(err)
	}
	m[key] = value
	out, _ := json.Marshal(m)
	return string(out)
}

func TestReadsTheConversationOfARecord(t *testing.T) {
	r := reader(t)
	at := func(ms int64) time.Time { return time.UnixMilli(ms) }
	user := func(id string, data map[string]any) string { return event("user.message", id, at(2000), data) }
	answer := func(text, thought string, ms int64) string {
		return event("assistant.message", "a", at(ms), map[string]any{"content": text, "reasoningText": thought, "model": "gpt-5.6"})
	}
	tool := func(call, name string, args map[string]any) string {
		return event("tool.execution_start", call, at(3500), map[string]any{"toolCallId": call, "toolName": name, "arguments": args})
	}
	done := func(call, output string) string {
		return event("tool.execution_complete", call, at(3600), map[string]any{"toolCallId": call, "success": true, "result": map[string]string{"content": output}})
	}
	mcp := event("tool.execution_start", "m", at(3500), map[string]any{"toolCallId": "m", "toolName": "ocman-sessions", "mcpServerName": "ocman", "mcpToolName": "sessions"})
	writeSession(t, r.root, cliID, "cwd: /work/\nname: ''\n",
		event("session.start", "s", at(1500), map[string]any{"startTime": "1970-01-01T00:00:01.000Z", "context": map[string]string{"cwd": "/elsewhere"}}),
		event("system.message", "x", at(1600), map[string]string{"content": "instructions"}),
		user("u1", map[string]any{"content": "first\nline"}),
		"{damaged",
		answer("Before", "Think", 3000),
		answer("After", "", 3100),
		tool("e", "edit", map[string]any{"path": "/work/a", "old_str": "x", "new_str": "y"}), done("e", "updated"),
		tool("c", "create", map[string]any{"path": "/work/b", "file_text": "z"}), done("c", "created"),
		tool("v", "view", map[string]any{"path": "/work/b"}), done("v", "z"),
		tool("r", "report_intent", map[string]any{"intent": "Look"}), done("r", "ok"), done("unknown", "x"),
		mcp, done("m", "sent"),
		user("skill", map[string]any{"content": "injected", "source": "skill-pdf"}),
		user("auto", map[string]any{"content": "go on", "isAutopilotContinuation": true}),
		with(answer("subagent", "", 3700), "agentId", "sub"),
		with(answer("copy", "", 3700), "checkpoint", true),
		tool("b", "bash", map[string]any{"command": "sleep 9"}),
		event("abort", "x", at(4000), map[string]string{"reason": "user_initiated"}),
		user("u2", map[string]any{"content": "second"}),
		user("u3", map[string]any{"content": "third", "source": "user"}),
		event("session.shutdown", "x", at(9000), map[string]any{}),
	)
	appendTo(filepath.Join(sessionDir(r.root, cliID), eventsFile), strings.TrimSuffix(answer("half", "", 9999), "}")) // damaged too

	snapshot, got := r.read(t, cliID)
	equal(t, got, "0 user text first\nline", "1 assistant reasoning Think", "1 assistant text Before\n\nAfter",
		`1 assistant tool edit completed {"filePath":"/work/a","newString":"y","oldString":"x","path":"/work/a"} updated`,
		`1 assistant tool write completed {"content":"z","filePath":"/work/b","path":"/work/b"} created`,
		`1 assistant tool read completed {"filePath":"/work/b","path":"/work/b"} z`,
		`1 assistant tool report_intent completed {"intent":"Look"} ok`, `1 assistant tool ocman_sessions completed {} sent`,
		`1 assistant tool bash error {"command":"sleep 9"} Stopped before it finished.`,
		"2 user text second", "3 user text third")
	if s := snapshot.Session; s.Title != "first" || s.Directory != "/work" || s.TimeCreated != 1000 || s.TimeUpdated != 3600 || s.Platform != ID || snapshot.Partial {
		t.Fatalf("session = %+v", s)
	}
	entries, err := r.HistoryInventory(t.Context())
	if err != nil || len(entries) != 1 || entries[0].Version != snapshot.Version {
		t.Fatalf("inventory = %+v, %v; snapshot version %s", entries, err, snapshot.Version)
	}
	// A new title is imported even if the conversation is the same.
	writeSession(t, r.root, cliID, "cwd: /work\nname: Renamed by the user\n")
	if renamed, _ := r.read(t, cliID); renamed.Session.Title != "Renamed by the user" || renamed.Version == snapshot.Version {
		t.Fatalf("renamed = %+v", renamed)
	}
}

func TestALineThatIsStillBeingWrittenIsLeftOut(t *testing.T) {
	r := reader(t)
	writeSession(t, r.root, cliID, "cwd: /work\n", cliTurn("one", 1)...)
	path := filepath.Join(sessionDir(r.root, cliID), eventsFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data[:len(data)-1], 0o600); err != nil {
		t.Fatal(err)
	}
	_, got := r.read(t, cliID)
	equal(t, got, "0 user text one")
}

func TestARewindRemovesTurns(t *testing.T) {
	for name, test := range map[string]struct {
		data map[string]any
		want []string
	}{
		"to the end":    {map[string]any{"upToEventId": "utwo", "eventsRemoved": 4}, []string{"0 user text one", "1 assistant text answer to one", "2 user text four", "3 assistant text answer to four"}},
		"listed events": {map[string]any{"upToEventId": "utwo", "eventIds": []string{"utwo", "atwo"}}, []string{"0 user text one", "1 assistant text answer to one", "2 user text three", "3 assistant text answer to three", "4 user text four", "5 assistant text answer to four"}},
		"unknown event": {map[string]any{"upToEventId": "gone"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := reader(t)
			lines := slices.Concat(cliTurn("one", 1), cliTurn("two", 2), cliTurn("three", 3),
				[]string{event("session.snapshot_rewind", "r", time.Unix(4, 0), test.data)}, cliTurn("four", 5))
			writeSession(t, r.root, cliID, "cwd: /work\n", lines...)
			_, got := r.read(t, cliID)
			if test.want == nil {
				if len(got) != 8 {
					t.Fatalf("kept %q", got)
				}
				return
			}
			equal(t, got, test.want...)
		})
	}
}

func TestOnlyTheLastTurnsFailureIsReported(t *testing.T) {
	root, at := t.TempDir(), time.Unix(1, 0)
	fail := event("session.error", "e", at, map[string]string{"errorType": "quota", "message": "No quota"})
	for want, lines := range map[string][]string{
		"No quota": slices.Concat(cliTurn("one", 1), []string{event("user.message", "u", at, map[string]string{"content": "two"}), fail}),
		"":         slices.Concat([]string{event("user.message", "u", at, map[string]string{"content": "zero"}), fail}, cliTurn("one", 1)),
	} {
		_ = os.RemoveAll(sessionDir(root, cliID))
		writeSession(t, root, cliID, "", lines...)
		if stored, err := readStored(t.Context(), root, cliID); err != nil || stored.Failure != want {
			t.Errorf("failure = %q, %v; want %q", stored.Failure, err, want)
		}
	}
	if _, err := readStored(t.Context(), root, "none"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing record = %v", err)
	}
}

func TestAnUnreadableHomeIsNotAnEmptyHistory(t *testing.T) {
	r, ctx := reader(t), t.Context()
	if entries, err := r.HistoryInventory(ctx); err != nil || len(entries) != 0 {
		t.Fatalf("a home without sessions = %+v, %v", entries, err)
	}
	for _, id := range []string{cliID, "../escape"} {
		if _, err := r.HistorySnapshot(ctx, id); !errors.Is(err, platforms.ErrNotFound) {
			t.Errorf("%s: snapshot = %v", id, err)
		}
		if _, err := r.SessionIdentityMetadata(ctx, id); !errors.Is(err, platforms.ErrNotFound) {
			t.Errorf("%s: metadata = %v", id, err)
		}
	}
	// A directory that Copilot left without a record is no session.
	writeSession(t, r.root, cliID, "cwd: /work\n")
	if entries, err := r.HistoryInventory(ctx); err != nil || len(entries) != 0 {
		t.Fatalf("an unused session = %+v, %v", entries, err)
	}
	for name, workspace := range map[string]string{"broken": "\t: [", "no directory": "name: x\n"} {
		writeSession(t, r.root, cliID, workspace)
		appendTo(filepath.Join(sessionDir(r.root, cliID), eventsFile), cliTurn("one", 1)...)
		if _, err := r.HistorySnapshot(ctx, cliID); !errors.Is(err, platforms.ErrHistoryUnavailable) {
			t.Errorf("%s: snapshot = %v", name, err)
		}
		if _, err := r.SessionIdentityMetadata(ctx, cliID); !errors.Is(err, platforms.ErrHistoryUnavailable) {
			t.Errorf("%s: metadata = %v", name, err)
		}
	}
	r.root = filepath.Join(r.root, "missing")
	if _, err := r.HistoryInventory(ctx); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Errorf("missing home = %v", err)
	}
	if rows, err := r.AgentSessions(ctx); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Errorf("sessions of a missing home = %+v, %v", rows, err)
	}
}

func TestKeepsAPromptThatLooksLikeAnEnvelope(t *testing.T) {
	r := reader(t)
	const prompt = "<USER_REQUEST>\ntemplate\n</USER_REQUEST>\nand more"
	writeSession(t, r.root, cliID, "cwd: /work\n", event("user.message", "u", time.Unix(1, 0), map[string]string{"content": prompt}))
	snapshot, err := r.HistorySnapshot(t.Context(), cliID)
	if err != nil || len(snapshot.Parts) != 1 {
		t.Fatalf("snapshot = %+v, %v", snapshot, err)
	}
	var part struct{ Text string }
	if err := json.Unmarshal(snapshot.Parts[0].Data, &part); err != nil || part.Text != prompt {
		t.Fatalf("prompt = %q, %v", part.Text, err)
	}
}

func TestStopsReadingWhenCancelled(t *testing.T) {
	r := reader(t)
	writeSession(t, r.root, cliID, "cwd: /work\n", cliTurn("one", 1)...)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.HistorySnapshot(ctx, cliID); !errors.Is(err, context.Canceled) {
		t.Errorf("snapshot = %v", err)
	}
	if _, err := readStored(ctx, r.root, cliID); !errors.Is(err, context.Canceled) {
		t.Errorf("record = %v", err)
	}
}

func TestAnUnreadableBindingFailsClosed(t *testing.T) {
	fakePath(t)
	p, ctx := newTestPlatform(t, testConfig(t)), t.Context()
	writeSession(t, p.Root, cliID, "cwd: /work\n", cliTurn("one", 1)...)
	bindSession(t, p, `{`)
	_, inventory := p.HistoryInventory(ctx)
	_, snapshot := p.HistorySnapshot(ctx, cliID)
	_, metadata := p.SessionIdentityMetadata(ctx, cliID)
	_, checkouts := p.WorktreeRuntimeSessions(ctx)
	_, checkout := p.WorktreeRuntimeLifecycle(ctx, cliID)
	_, lifecycle := p.SessionLifecycle(ctx, cliID)
	for name, err := range map[string]error{"inventory": inventory, "snapshot": snapshot, "metadata": metadata, "checkouts": checkouts,
		"checkout": checkout, "lifecycle": lifecycle, "commit": p.HistoryCommitted(ctx, cliID, &db.HistorySnapshot{})} {
		if err == nil {
			t.Errorf("%s ignored a broken record", name)
		}
	}
	if err := p.HistoryCommitted(ctx, cliID, nil); err != nil {
		t.Error(err)
	}
}

// bindSession records cliID as started by Ocman.
func bindSession(t *testing.T, p *Platform, binding string) {
	t.Helper()
	bindings, err := filepath.Glob(filepath.Join(p.StateDir, "managed-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(bindings) == 0 {
		bindings = []string{bindingDir(p)}
		if err := os.MkdirAll(bindings[0], 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bindings[0], cliID+".json"), []byte(binding), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAManagedSessionKeepsItsOwnDirectory(t *testing.T) {
	fakePath(t)
	p, ctx := newTestPlatform(t, testConfig(t)), t.Context()
	bindSession(t, p, `{"directory":"/own","created":7}`)
	// Deleted by the user before its first prompt.
	if _, err := p.HistorySnapshot(ctx, cliID); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("deleted session = %v", err)
	}
	if entries, err := p.HistoryInventory(ctx); err != nil || len(entries) != 0 {
		t.Fatalf("inventory = %+v, %v", entries, err)
	}
	// Opening the session elsewhere in the CLI moves it there.
	writeSession(t, p.Root, cliID, "cwd: /elsewhere\n", cliTurn("one", 1)...)
	if snapshot, err := p.HistorySnapshot(ctx, cliID); err != nil || snapshot.Session.Directory != "/own" || snapshot.ProjectDirectory != "/own" {
		t.Fatalf("snapshot = %+v, %v", snapshot, err)
	}
	if _, err := p.WorktreeRuntimeLifecycle(ctx, "other"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("unknown checkout = %v", err)
	}
}

func TestASessionOfAnEndedProcessIsNotHeld(t *testing.T) {
	root := t.TempDir()
	dir := sessionDir(root, cliID)
	if held(root, cliID) {
		t.Fatal("a missing session is held")
	}
	writeSession(t, root, cliID, "")
	release := hold(dir)
	if !held(root, cliID) {
		t.Fatal("an open session is not held")
	}
	release()
	ended := exec.Command("/usr/bin/true")
	if err := ended.Run(); err != nil {
		t.Fatal(err)
	}
	mark := func(pid int, files ...string) {
		for _, suffix := range files {
			appendTo(filepath.Join(dir, fmt.Sprintf("inuse.%d.%s", pid, suffix)), "")
		}
	}
	mark(ended.Process.Pid, "lock", "hold")
	appendTo(filepath.Join(dir, "inuse.x.lock"), "")
	if held(root, cliID) {
		t.Fatal("the files of an ended process hold the session")
	}
	mark(os.Getpid(), "lock", "hold") // a new process got the old ID
	if held(root, cliID) {
		t.Fatal("a lock nobody holds counts")
	}
	if err := os.Remove(filepath.Join(dir, fmt.Sprintf("inuse.%d.hold", os.Getpid()))); err != nil {
		t.Fatal(err)
	}
	if !held(root, cliID) {
		t.Fatal("a running process without a lock file does not count")
	}
}

func TestUsesTheCopilotHomeOfTheCLI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("COPILOT_HOME", "")
	if got := DefaultHome(); got != filepath.Join(home, ".copilot") {
		t.Fatalf("default home = %q", got)
	}
	t.Setenv("COPILOT_HOME", "/elsewhere")
	if got := DefaultHome(); got != "/elsewhere" {
		t.Fatalf("COPILOT_HOME ignored: %q", got)
	}
	cfg, missing := testConfig(t), filepath.Join(home, "missing")
	for name, broken := range map[string]Config{
		"relative home": {Root: "relative", DataDir: cfg.DataDir, State: cfg.State},
		"no data dir":   {Root: cfg.Root, State: cfg.State},
		"no state":      {Root: cfg.Root, DataDir: cfg.DataDir},
		"missing home":  {Root: missing, DataDir: cfg.DataDir, State: cfg.State},
	} {
		if _, err := NewManaged(t.Context(), broken); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if _, err := os.Lstat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("created the Copilot home: %v", err)
	}
	// The source key keeps the configured path; bindings follow the directory.
	real := cfg.Root
	cfg.Root = filepath.Join(home, "link")
	if err := os.Symlink(real, cfg.Root); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	p := newTestPlatform(t, cfg)
	if id, err := p.HistoryIdentity(t.Context()); err != nil || id.SourceKey != cfg.Root || id.Name != "GitHub Copilot" || p.Root != real || p.Available(t.Context()) {
		t.Fatalf("identity = %+v, %v; root %s", id, err, p.Root)
	}
	if p.ID() != ID || p.DisplayName() != "GitHub Copilot" {
		t.Fatal("unexpected platform description")
	}
}

// What an open session uses must not depend on what Ocman thinks of it.
func TestOpenCheckoutsAreTheOnesInUseNow(t *testing.T) {
	fakePath(t)
	p, ctx := newTestPlatform(t, testConfig(t)), t.Context()
	check := func(want ...string) {
		t.Helper()
		got, err := p.OpenCheckouts(ctx)
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("open checkouts = %q, %v; want %q", got, err, want)
		}
	}
	check() // no sessions yet
	starting, unprompted := uuid.NewString(), uuid.NewString()
	writeSession(t, p.Root, cliID, "cwd: /work/\n", cliTurn("one", 1)...)
	writeSession(t, p.Root, starting, "")
	writeSession(t, p.Root, unprompted, "cwd: /unprompted\n")
	check()
	release := hold(sessionDir(p.Root, cliID))
	defer hold(sessionDir(p.Root, starting))()
	defer hold(sessionDir(p.Root, unprompted))()
	check("/unprompted", "/work")
	// Ocman continued it in one directory, and the CLI opened it in another.
	bindSession(t, p, `{"directory":"/own","created":7}`)
	check("/own", "/unprompted", "/work")
	bindings, _ := filepath.Glob(filepath.Join(p.StateDir, "managed-*"))
	if err := os.WriteFile(filepath.Join(bindings[0], unprompted+".json"), []byte(`{"directory":"/unprompted","created":7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	check("/own", "/work")
	if err := os.WriteFile(filepath.Join(sessionDir(p.Root, cliID), workspaceFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := p.OpenCheckouts(ctx); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("an open session in an unknown directory = %q, %v", got, err)
	}
	release()
	check()
	// Nothing tells whether a Copilot has this one open.
	broken := sessionDir(p.Root, uuid.NewString())
	if err := os.Mkdir(broken, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(broken, 0o700) })
	if _, err := os.ReadDir(broken); err == nil {
		t.Skip("this user can list every directory")
	}
	if got, err := p.OpenCheckouts(ctx); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("a session that cannot be listed = %q, %v", got, err)
	}
}

func TestTheSupervisorKeepsTheHomeTheReaderUses(t *testing.T) {
	fakePath(t)
	cfg := testConfig(t)
	real, link := cfg.Root, filepath.Join(cfg.DataDir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	cfg.Root = link
	p := newTestPlatform(t, cfg)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if args := p.Manager.Runtime.Args(); !slices.Contains(args, real) || slices.Contains(args, link) {
		t.Fatalf("supervisor arguments = %q, want the home %s", args, real)
	}
}

func TestAddsOcmansSkillsToTheCopilotHome(t *testing.T) {
	fakePath(t)
	cfg := testConfig(t)
	cfg.Skills = map[string][]byte{"ocman-sessions": []byte("catalog")}
	own := filepath.Join(cfg.Root, "skills", "mine", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
		t.Fatal(err)
	}
	appendTo(own, "my skill")
	newTestPlatform(t, cfg)
	if got, err := os.ReadFile(filepath.Join(cfg.Root, "skills", "ocman-sessions", "SKILL.md")); err != nil || !strings.HasPrefix(string(got), "catalog") {
		t.Errorf("skill = %q, %v", got, err)
	}
	if got, err := os.ReadFile(own); err != nil || string(got) != "my skill\n" {
		t.Errorf("the user's skill = %q, %v", got, err)
	}
	// A home that cannot take skills still works.
	cfg = testConfig(t)
	cfg.Skills = map[string][]byte{"ocman-sessions": []byte("catalog")}
	appendTo(filepath.Join(cfg.Root, "skills"), "a file")
	if _, err := newTestPlatform(t, cfg).HistoryInventory(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestInspectionRequiresARecentCLIAndTmux(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	check := func(what string, ready bool, version, detail string) {
		t.Helper()
		got, err := InspectConfiguration(t.Context())
		if err != nil || got.Ready != ready || got.NativeVersion != version || !strings.Contains(got.Prerequisites[0].Detail+got.Prerequisites[1].Detail, detail) {
			t.Errorf("%s = %+v, %v", what, got, err)
		}
	}
	cli := func(body string) { testutil.WriteScript(t, filepath.Join(dir, "copilot"), "#!/bin/sh\n"+body+"\n") }
	check("missing CLI", false, "", "copilot not found")
	cli("echo 'GitHub Copilot CLI 1.0.129.'")
	check("missing tmux", false, "1.0.129", "Install tmux")
	testutil.WriteScript(t, filepath.Join(dir, "tmux"), "#!/bin/sh\nexit 0\n")
	check("installed CLI", true, "1.0.129", "copilot 1.0.129")
	for body, version := range map[string]string{"echo 0.0.355; echo Commit: 1234567": "0.0.355", "echo 1.0.80": "1.0.80"} {
		cli(body)
		check(body, false, version, "too old")
	}
	for body, version := range map[string]string{"echo 1.0.81": "1.0.81", "echo 1.1.0": "1.1.0", "echo 2.0.0-beta": "2.0.0"} {
		cli(body)
		check(body, true, version, "copilot "+version)
	}
	for _, body := range []string{"echo unknown", "echo 1.0.129; exit 1"} {
		cli(body)
		check(body, false, "", "copilot --version failed")
	}
}

func TestExplainsARefusedPrompt(t *testing.T) {
	for want, err := range map[string]error{
		"could not finish this turn.":      errors.New("closed"),
		"copilot login":                    &acpError{Code: codeAuthRequired},
		"finish this turn (error -32603).": &acpError{Code: -32603, Message: "quotes the prompt"},
	} {
		if got := failure(err); !strings.Contains(got, want) || strings.Contains(got, "quotes") {
			t.Errorf("failure(%v) = %q", err, got)
		}
	}
}

// A session that is open in the CLI may not be imported yet, so removing its
// worktree must not depend on ocman's own list.
func TestCheckoutInventoryHasTheSessionsOfTheCLI(t *testing.T) {
	fakePath(t)
	p, ctx := newTestPlatform(t, testConfig(t)), t.Context()
	if rows, err := p.WorktreeRuntimeSessions(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("empty home = %+v, %v", rows, err)
	}
	opened, abandoned, moved := uuid.NewString(), uuid.NewString(), uuid.NewString()
	writeSession(t, p.Root, cliID, "cwd: /work/\nname: Mine\n", cliTurn("one", 1)...)
	writeSession(t, p.Root, opened, "cwd: /opened\n")
	writeSession(t, p.Root, abandoned, "{") // unreadable, but nothing can use it
	writeSession(t, p.Root, moved, "name: no directory\n", event("session.start", "s", time.Unix(1, 0), map[string]any{"context": map[string]string{"cwd": "/recorded"}}))
	defer hold(sessionDir(p.Root, opened))()
	want := map[string]string{cliID: "/work", opened: "/opened", moved: "/recorded"}
	check := func() {
		t.Helper()
		rows, err := p.WorktreeRuntimeSessions(ctx)
		if err != nil || len(rows) != len(want) {
			t.Fatalf("inventory = %+v, %v", rows, err)
		}
		for _, row := range rows {
			if row.Directory != want[row.ID] {
				t.Errorf("%s runs in %s, want %s", row.ID, row.Directory, want[row.ID])
			}
		}
	}
	check()
	if life, err := p.WorktreeRuntimeLifecycle(ctx, opened); err != nil || life.Directory != "/opened" {
		t.Fatalf("lifecycle = %+v, %v", life, err)
	}
	// Ocman's own record comes first and hides Copilot's.
	bindSession(t, p, `{"directory":"/own","created":7}`)
	want[cliID] = "/own"
	check()
	// Ocman's PATH can lack the CLI that a terminal runs.
	t.Setenv("PATH", t.TempDir())
	if p.CLI = "copilot"; p.Available(ctx) {
		t.Fatal("the CLI is still there")
	}
	check()

	if err := os.WriteFile(filepath.Join(sessionDir(p.Root, moved), workspaceFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rows, err := p.WorktreeRuntimeSessions(ctx); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("unreadable session = %+v, %v", rows, err)
	}
	if err := os.RemoveAll(sessionDir(p.Root, moved)); err != nil {
		t.Fatal(err)
	}
	delete(want, moved)
	check()
	defer hold(sessionDir(p.Root, abandoned))()
	if rows, err := p.WorktreeRuntimeSessions(ctx); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("unreadable open session = %+v, %v", rows, err)
	}
}

// Notifications and plugins ask for it, also after a restart.
func TestTheLatestMessageIsKnownWithoutASupervisor(t *testing.T) {
	fakePath(t)
	cfg, ctx := testConfig(t), t.Context()
	p := newTestPlatform(t, cfg)
	bindSession(t, p, `{"directory":"/work","created":7}`)
	writeSession(t, p.Root, cliID, "cwd: /work\n", cliTurn("one", 1)...)
	snapshot, err := p.HistorySnapshot(ctx, cliID)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.HistoryCommitted(ctx, cliID, snapshot); err != nil {
		t.Fatal(err)
	}
	life, err := newTestPlatform(t, cfg).SessionLifecycle(ctx, cliID)
	if err != nil || life.LatestMessageID != cliID+":acp:1" || life.LatestMessageRole != "assistant" || life.LatestMessageCreated == 0 {
		t.Fatalf("lifecycle = %+v, %v", life, err)
	}
}
