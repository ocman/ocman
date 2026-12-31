package kiro

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

func TestImportsLocalSessionsWithNativeTimes(t *testing.T) {
	store := newStore(t)
	store.set(cliID+".cwd", "/work")
	store.add(cliID+".turns", "first")
	store.add(cliID+".turns", "second")
	store.set("cloud", "")
	p := fakeKiro(t, testConfig(t))
	if entries, err := p.HistoryInventory(t.Context()); err != nil || len(entries) != 1 || entries[0].ID != cliID {
		t.Fatalf("inventory = %+v, %v", entries, err)
	}
	snapshot, err := p.HistorySnapshot(t.Context(), cliID)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Messages) != 4 || len(snapshot.Parts) != 4 || snapshot.Session.Directory != "/work" || snapshot.Session.Title != "Echo" {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	var data db.MessageData
	const start = 1798711200000 // 2026-12-31T10:00:00Z
	if err := json.Unmarshal(snapshot.Messages[1].Data, &data); err != nil || *data.Time != (db.TimeInfo{Created: start + 1000, Completed: start + 2000}) {
		t.Fatalf("answer time = %+v, %v", data.Time, err)
	}
	if !strings.Contains(string(snapshot.Parts[1].Data), "part one, part two") {
		t.Fatalf("answer = %s", snapshot.Parts[1].Data)
	}
	if p.Current() != nil {
		t.Fatal("reading history started a supervisor")
	}
}

func TestOriginReadsKirosOwnFields(t *testing.T) {
	const meta = `"_meta":{"kiro":{"messageId":"m1","timestamp":"2026-12-31T10:00:01.000Z"}}`
	for update, wantID := range map[string]string{
		`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"x"},` + meta + `}`:  "m1",
		`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"x"},` + meta + `}`: "",
		`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"x"},` + meta + `}`: "",
		`{"sessionUpdate":"tool_call","toolCallId":"t","title":"x",` + meta + `}`:                   "",
		`{"sessionUpdate":"tool_call_update","toolCallId":"t",` + meta + `}`:                        "",
	} {
		var u acp.SessionUpdate
		if err := json.Unmarshal([]byte(update), &u); err != nil {
			t.Fatal(err)
		}
		if id, at := origin(acp.SessionNotification{Update: u}); id != wantID || at != 1798711201000 {
			t.Errorf("origin of %s = %q, %d", update, id, at)
		}
	}
	for _, meta := range []string{`{}`, `{"kiro":7}`, `{"kiro":{}}`} {
		var u acp.SessionUpdate
		if err := json.Unmarshal([]byte(`{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"x"},"_meta":`+meta+`}`), &u); err != nil {
			t.Fatal(err)
		}
		if id, at := origin(acp.SessionNotification{Update: u}); id != "" || at != 0 {
			t.Errorf("origin with %s = %q, %d", meta, id, at)
		}
	}
}

func TestOnlySessionsOnThisMachineAreLocal(t *testing.T) {
	for meta, want := range map[string]bool{
		"":   true,
		`{}`: true,
		`{"source":"local","executionTarget":{"kind":"local"}}`: true,
		`{"source":"remote"}`: false,
		`{"source":"local","executionTarget":{"kind":"cloud-sandbox"}}`: false,
		`7`: false,
	} {
		info := acp.SessionInfo{}
		if meta != "" {
			info.Meta = acp.Meta{"kiro": json.RawMessage(meta)}
		}
		if got := localSession(info); got != want {
			t.Errorf("localSession(%s) = %v", meta, got)
		}
	}
}

func TestUnusableKiroSaysWhatToDo(t *testing.T) {
	for file, want := range map[string]string{"signed-out": "kiro-cli login", "v2": "update kiro-cli"} {
		store := newStore(t)
		store.set(file, "")
		if _, err := fakeKiro(t, testConfig(t)).HistoryInventory(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %v, want %q", file, err, want)
		}
	}
}

func TestUsesTheKiroHomeOfTheCLI(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "user")
	standard := filepath.Join(home, ".kiro")
	if err := os.MkdirAll(standard, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	for value, want := range map[string]string{
		"": standard, "relative": standard, "/": standard, base: standard, home: standard,
		"/elsewhere": "/elsewhere", filepath.Join(home, "work"): filepath.Join(home, "work"),
	} {
		t.Setenv("KIRO_HOME", value)
		if got := DefaultHome(); got != want {
			t.Errorf("KIRO_HOME=%q gives %q, want %q", value, got, want)
		}
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(standard, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KIRO_HOME", "/stale")
	for home, want := range map[string]string{standard: "", link: "", "": "", "/work": "KIRO_HOME=/work"} {
		env := childEnv(home)
		i := slices.IndexFunc(env, func(v string) bool { return strings.HasPrefix(v, "KIRO_HOME=") })
		if (want == "") != (i < 0) || (i >= 0 && env[i] != want) {
			t.Errorf("environment for %q sets KIRO_HOME at %d", home, i)
		}
	}
}

func TestRequiresAnExistingHomeAndState(t *testing.T) {
	cfg := testConfig(t)
	missing := filepath.Join(cfg.DataDir, "missing")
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
		t.Errorf("created the Kiro home: %v", err)
	}
}

func TestAddsOcmansSkillsWithoutTouchingTheUsers(t *testing.T) {
	cfg := testConfig(t)
	cfg.Skills = map[string][]byte{"ocman-sessions": []byte("catalog"), "ocman-inbox": []byte("catalog")}
	skill := func(name string) string { return filepath.Join(cfg.Root, "skills", name, "SKILL.md") }
	if err := os.MkdirAll(filepath.Dir(skill("ocman-inbox")), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill("ocman-inbox"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeKiro(t, cfg)
	if got, err := os.ReadFile(skill("ocman-sessions")); err != nil || !strings.HasPrefix(string(got), "catalog") {
		t.Errorf("catalog skill = %q, %v", got, err)
	}
	if got, err := os.ReadFile(skill("ocman-inbox")); err != nil || string(got) != "mine" {
		t.Errorf("the user's skill = %q, %v", got, err)
	}

	// A skills directory that cannot be written does not disable Kiro.
	store, broken := newStore(t), testConfig(t)
	store.set(cliID+".cwd", "/work")
	broken.Skills = cfg.Skills
	if err := os.WriteFile(filepath.Join(broken.Root, "skills"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if entries, err := fakeKiro(t, broken).HistoryInventory(t.Context()); err != nil || len(entries) != 1 {
		t.Fatalf("inventory = %+v, %v", entries, err)
	}
}

func TestDescribesSessionsWithoutStartingKiro(t *testing.T) {
	newStore(t).set("signed-out", "")
	p, ctx := fakeKiro(t, testConfig(t)), t.Context()
	if p.ID() != ID || p.DisplayName() != "Kiro" || !p.Available(ctx) {
		t.Fatal("unexpected platform description")
	}
	if caps := p.Capabilities(); !caps.Composer || !caps.AutoApprove || !caps.ModelCatalog {
		t.Fatalf("capabilities = %+v", caps)
	}
	if life, err := p.SessionLifecycle(ctx, "other"); err != nil || !life.ReadOnly {
		t.Fatalf("an ID Ocman cannot record = %+v, %v", life, err)
	}
	if err := p.HistoryCommitted(ctx, "other", &db.HistorySnapshot{}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.SessionIdentityMetadata(ctx, cliID); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("metadata = %v", err)
	}
	if err := p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: cliID, Message: "hi"}); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("claimed a session Kiro cannot list: %v", err)
	}

	bindSession(t, p, `{"directory":"/work","created":7}`)
	if row, err := p.SessionIdentityMetadata(ctx, newID); err != nil || row.Directory != "/work" || row.TimeCreated != 7 {
		t.Fatalf("metadata = %+v, %v", row, err)
	}
	if life, err := p.SessionLifecycle(ctx, newID); err != nil || life.ReadOnly || life.External {
		t.Fatalf("lifecycle = %+v, %v", life, err)
	}
	for _, snapshot := range []*db.HistorySnapshot{nil, {}} {
		if err := p.HistoryCommitted(ctx, newID, snapshot); err != nil {
			t.Fatal(err)
		}
	}
	if rows, err := p.WorktreeRuntimeSessions(ctx); err != nil || len(rows) != 1 || rows[0].Directory != "/work" {
		t.Fatalf("checkout inventory = %+v, %v", rows, err)
	}
	if life, err := p.WorktreeRuntimeLifecycle(ctx, newID); err != nil || life.Directory != "/work" || life.Status != db.StatusDone {
		t.Fatalf("checkout lifecycle = %+v, %v", life, err)
	}
	if _, err := p.WorktreeRuntimeLifecycle(ctx, cliID); err == nil {
		t.Fatal("described a session a signed-out Kiro cannot list")
	}
}

// A session just started in the CLI is not imported yet, but uses its checkout.
func TestCheckoutInventoryAsksKiroForSessions(t *testing.T) {
	store := newStore(t)
	store.set(cliID+".cwd", "/cli")
	store.set("cloud", "")
	p, ctx := fakeKiro(t, testConfig(t)), t.Context()
	bindSession(t, p, `{"directory":"/work","created":7}`)
	rows, err := p.WorktreeRuntimeSessions(ctx)
	if err != nil || len(rows) != 2 || rows[0].ID != newID || rows[1].ID != cliID || rows[1].Directory != "/cli" {
		t.Fatalf("checkout inventory = %+v, %v", rows, err)
	}
	if life, err := p.WorktreeRuntimeLifecycle(ctx, cliID); err != nil || life.Directory != "/cli" {
		t.Fatalf("CLI session = %+v, %v", life, err)
	}
	if _, err := p.WorktreeRuntimeLifecycle(ctx, "unknown"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("unknown session = %v", err)
	}
	store.set("v2", "")
	if rows, err := p.WorktreeRuntimeSessions(ctx); err == nil {
		t.Fatalf("a signed-in Kiro without a session list reported %+v", rows)
	}
	if err := os.Remove(store.path("v2")); err != nil {
		t.Fatal(err)
	}
	store.set("broken", "")
	if rows, err := p.WorktreeRuntimeSessions(ctx); err == nil {
		t.Fatalf("a failing Kiro reported %+v", rows)
	}
}

// An unreadable record must never look like an unused checkout.
func TestUnreadableRecordFailsClosed(t *testing.T) {
	newStore(t)
	p, ctx := fakeKiro(t, testConfig(t)), t.Context()
	bindSession(t, p, `{`)
	_, inventory := p.WorktreeRuntimeSessions(ctx)
	_, checkout := p.WorktreeRuntimeLifecycle(ctx, newID)
	_, lifecycle := p.SessionLifecycle(ctx, newID)
	_, metadata := p.SessionIdentityMetadata(ctx, newID)
	committed := p.HistoryCommitted(ctx, newID, &db.HistorySnapshot{})
	for name, err := range map[string]error{"inventory": inventory, "checkout": checkout, "lifecycle": lifecycle, "metadata": metadata, "commit": committed} {
		if err == nil {
			t.Errorf("%s succeeded", name)
		}
	}
}

func TestReadingAndSendingTakeTurnsPerSession(t *testing.T) {
	store := newStore(t)
	store.set(cliID+".cwd", "/work")
	p := fakeKiro(t, testConfig(t))
	release, err := p.Hold(t.Context(), cliID)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	read, sent := make(chan error, 1), make(chan error, 1)
	go func() { _, err := p.HistorySnapshot(ctx, cliID); read <- err }()
	go func() { sent <- p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: cliID}) }()
	if _, err := p.HistorySnapshot(t.Context(), "other"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("another session waited: %v", err)
	}
	cancel()
	if err := errors.Join(<-read, <-sent); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait = %v", err)
	}
	go func() { _, err := p.HistorySnapshot(t.Context(), cliID); read <- err }()
	release()
	if err := <-read; err != nil {
		t.Fatalf("read after release = %v", err)
	}
}

// Kiro has no switch that removes every tool. Read .agents/platforms.md before
// adding a helper here.
func TestToolFreeHelperIsNotOffered(t *testing.T) {
	if _, ok := any((*Platform)(nil)).(platforms.ToolFreeHelper); ok {
		t.Fatal("this platform can't guarantee a helper without tools")
	}
}

func TestInspectionRequiresACurrentCLIAndTmux(t *testing.T) {
	previous := runVersion
	t.Cleanup(func() { runVersion = previous })
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if got, err := InspectConfiguration(t.Context()); err != nil || got.Ready || !strings.Contains(got.Prerequisites[0].Detail, "not found") {
		t.Fatalf("missing CLI = %+v, %v", got, err)
	}
	testutil.WriteScript(t, filepath.Join(dir, cliName), "#!/bin/sh\necho 'kiro-cli 3.14.0'\n")
	if got, err := InspectConfiguration(t.Context()); err != nil || got.Ready || !got.Prerequisites[0].OK || !strings.Contains(got.Prerequisites[1].Detail, "Install tmux") {
		t.Fatalf("missing tmux = %+v, %v", got, err)
	}
	testutil.WriteScript(t, filepath.Join(dir, "tmux"), "#!/bin/sh\nexit 0\n")
	if got, err := InspectConfiguration(t.Context()); err != nil || !got.Ready || got.NativeVersion != "3.14.0" {
		t.Fatalf("installed CLI = %+v, %v", got, err)
	}
	p := fakeKiro(t, testConfig(t))
	for output, want := range map[string]string{"kiro-cli 2.36.0": "too old", "kiro 3.0.0": "failed", "kiro-cli next": "failed", "": "failed"} {
		runVersion = func(context.Context, string) ([]byte, error) { return []byte(output), nil }
		if got, err := p.InspectConnection(t.Context()); err != nil || got.Ready || !strings.Contains(got.Prerequisites[0].Detail, want) {
			t.Errorf("%q = %+v, %v; want %q", output, got, err, want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.InspectConnection(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled inspection = %v", err)
	}
}

func TestProviderCommandIgnoresOtherPlatforms(t *testing.T) {
	if RunProviderCommand([]string{"provider", "grok"}) || RunProviderCommand(nil) {
		t.Fatal("Kiro claimed an unrelated command")
	}
	if c := agent().Command; c == nil || launchCommand("k").Executable != "k" {
		t.Fatal("unexpected launch command")
	}
}
