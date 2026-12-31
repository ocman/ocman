package grok

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
)

// cliPlatform is a platform with a running supervisor, next to a session with
// one turn that was started in the CLI. Its directory is work, and files in
// control change what the fake Grok answers. before runs ahead of the supervisor.
func cliPlatform(t *testing.T, before ...func(*Platform)) (p *Platform, control, work string) {
	t.Helper()
	control, bin := testutil.ShortTempDir(t, "gkc-"), t.TempDir()
	work = t.TempDir()
	t.Setenv("OCMAN_GROK_TEST_STATE", control)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(control, "cwd"), []byte(work), 0o600); err != nil {
		t.Fatal(err)
	}
	addTurn(control, "one")
	cli, cfg := filepath.Join(bin, "grok"), testConfig(t)
	testutil.WriteScript(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nexit 0\n")
	testutil.WriteScript(t, cli, `#!/bin/sh
[ "$*" = --version ] && { echo 'grok 2.0.31 (test)'; exit 0; }
OCMAN_GROK_TEST_PROCESS=1 exec '`+os.Args[0]+`' -test.run=TestGrokAgentProcess -- signed-in
`)
	p, err := newPlatform(t.Context(), cfg, cli, acpexec.Options{Command: launchCommand(cli)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	p.Slot.Wait() // startup recovery ran before the supervisor was recorded
	for _, prepare := range before {
		prepare(p)
	}

	socket := filepath.Join(testutil.ShortTempDir(t, "gks-"), "s")
	args := append([]string{"--socket", socket, "--spool", control, "--repo", cfg.DataDir}, providerCommand().Args(cli, cfg.Root, p.StateDir)...)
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
		RuntimeID: fmt.Sprintf("grok-test-%x-claim", identity[:3]), Endpoint: "unix://" + socket, Kind: ocruntime.KindProviderTmux,
	}); err != nil {
		t.Fatal(err)
	}
	return p, control, work
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func checkManaged(t *testing.T, p *Platform, want bool) {
	t.Helper()
	managed, err := p.Managed(managedID)
	rows, rowsErr := p.ManagedSessions(t.Context())
	if err := errors.Join(err, rowsErr); err != nil || managed != want || (len(rows) != 0) != want {
		t.Fatalf("managed = %v, records = %+v, %v; want managed = %v", managed, rows, err, want)
	}
}

func messageIDs(t *testing.T, p *Platform) (ids []string) {
	t.Helper()
	snapshot, err := p.HistorySnapshot(t.Context(), managedID)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range snapshot.Messages {
		ids = append(ids, m.ID)
	}
	return ids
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

func TestTheFirstMessageContinuesACLISession(t *testing.T) {
	p, control, work := cliPlatform(t)
	ctx := t.Context()

	// Opening the session and changing its settings claims nothing.
	if life, err := p.SessionLifecycle(ctx, managedID); err != nil || life.ReadOnly || !life.External {
		t.Fatalf("lifecycle = %+v, %v", life, err)
	}
	if access, err := p.SessionAccess(ctx, managedID); err != nil || access != platforms.SessionWritable {
		t.Fatalf("access = %v, %v", access, err)
	}
	rows := []db.Session{{ID: managedID, Status: db.StatusDone}, {ID: "done", Status: db.StatusDone}}
	if err := p.EnrichStoredSessions(ctx, rows, nil); err != nil || !rows[0].LiveConnection || rows[1].LiveConnection {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	rules := []platforms.PermissionRule{{Permission: "bash", Pattern: "*", Action: "deny"}}
	if err := p.SetPermissionRules(ctx, platforms.SetPermissionRulesRequest{SessionID: managedID, Rules: rules}); err != nil {
		t.Fatal(err)
	}
	if got, err := p.PermissionRules(ctx, managedID); err != nil || len(got) != 1 || !p.SupportsSessionPermissionRules(managedID) {
		t.Fatalf("rules = %+v, %v", got, err)
	}
	before := messageIDs(t, p)
	if err := p.HistoryCommitted(ctx, managedID, &db.HistorySnapshot{}); err != nil || len(before) != 2 {
		t.Fatalf("history = %q, %v", before, err)
	}
	open, closeStream := context.WithCancel(ctx)
	defer closeStream()
	var events stream
	streamed := make(chan error, 1)
	go func() { streamed <- p.ProxyEvents(open, managedID, &events, func() {}) }()
	checkManaged(t, p, false)
	if p.Current() != nil {
		t.Fatal("reading a CLI session attached a supervisor")
	}

	if err := p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: managedID, Message: "automatic", Automatic: true}); !errors.Is(err, platforms.ErrUserMustContinue) {
		t.Fatalf("automatic send = %v", err)
	}
	checkManaged(t, p, false)

	held := filepath.Join(control, "held")
	if err := os.WriteFile(held, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	automatic := false
	send := func(text string) error {
		return p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: managedID, Message: text, Automatic: automatic})
	}
	if err := send("refused"); !errors.Is(err, platforms.ErrBusy) || !strings.Contains(err.Error(), "open in another Grok program") {
		t.Fatalf("send to a held session = %v", err)
	}
	checkManaged(t, p, false)
	if err := os.Remove(held); err != nil {
		t.Fatal(err)
	}

	turn := func(text string, latest int) {
		t.Helper()
		if err := send(text); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the answer", func() bool {
			life, err := p.SessionLifecycle(ctx, managedID)
			return err == nil && life.Status == db.StatusDone && life.LatestMessageID == fmt.Sprintf("%s:acp:%d", managedID, latest)
		})
	}
	turn("two", 3)
	if life, err := p.SessionLifecycle(ctx, managedID); err != nil || life.External {
		t.Fatalf("claimed lifecycle = %+v, %v", life, err)
	}
	checkManaged(t, p, true)
	if row, err := p.WorktreeRuntimeLifecycle(ctx, managedID); err != nil || row.Directory != work {
		t.Fatalf("checkout = %+v, %v", row, err)
	}
	// The conversation that was already open follows the turn.
	eventually(t, "live events", func() bool { return strings.Contains(events.String(), managedID+":acp:3") })
	select {
	case err := <-streamed:
		t.Fatalf("the open stream ended: %v", err)
	default:
	}

	// The user continues in the CLI, which ocman imports, and comes back.
	addTurn(control, "three")
	if ids := messageIDs(t, p); len(ids) != 6 || ids[3] != managedID+":acp:3" || ids[5] != managedID+":acp:5" {
		t.Fatalf("imported %q", ids)
	}
	automatic = true // allowed now that the user continued it
	turn("four", 7)
	if ids := messageIDs(t, p); len(ids) != 8 || strings.Contains(events.String(), managedID+":acp:8") {
		t.Fatalf("imported %q", ids)
	}
	closeStream()
	if err := <-streamed; !errors.Is(err, context.Canceled) {
		t.Fatalf("stream = %v", err)
	}
}

func TestACLISessionThatCannotBeOpenedIsNotClaimed(t *testing.T) {
	for name, test := range map[string]struct {
		id      string
		prepare func(control, work string) error
		want    string
	}{
		"deleted": {managedID, func(control, _ string) error {
			return os.WriteFile(filepath.Join(control, "deleted"), nil, 0o600)
		}, "no longer exists in Grok"},
		"unknown":        {"77b74dc1-99aa-4973-97ac-b4ef5196d09b", func(string, string) error { return nil }, "no longer exists in Grok"},
		"directory gone": {managedID, func(_, work string) error { return os.Remove(work) }, "is not available"},
	} {
		t.Run(name, func(t *testing.T) {
			p, control, work := cliPlatform(t)
			if err := test.prepare(control, work); err != nil {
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

func TestACLISessionIsNotClaimedWhenGrokCannotListIt(t *testing.T) {
	p := fakeGrok(t, "signed-out")
	if err := p.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: managedID, Message: "two"}); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("send = %v", err)
	}
	checkManaged(t, p, false)
}

// A session open in the CLI cannot be imported, so only Grok knows it.
func TestCheckoutInventoryHasSessionsOcmanNeverImported(t *testing.T) {
	p, control, work := cliPlatform(t)
	if err := os.WriteFile(filepath.Join(control, "held"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.HistorySnapshot(t.Context(), managedID); !errors.Is(err, db.ErrHistoryChanged) {
		t.Fatalf("import = %v, want a deferred read", err)
	}
	check := func() {
		t.Helper()
		rows, err := p.WorktreeRuntimeSessions(t.Context())
		if err != nil || len(rows) != 1 || rows[0].ID != managedID || rows[0].Directory != work {
			t.Fatalf("checkout inventory = %+v, %v", rows, err)
		}
		if life, err := p.WorktreeRuntimeLifecycle(t.Context(), managedID); err != nil || life.Directory != work {
			t.Fatalf("checkout lifecycle = %+v, %v", life, err)
		}
	}
	check()
	if managed, err := p.Managed(managedID); err != nil || managed {
		t.Fatalf("managed = %v, %v", managed, err)
	}

	// Once continued, Ocman's record and Grok's entry are one session.
	if err := os.Remove(filepath.Join(control, "held")); err != nil {
		t.Fatal(err)
	}
	if err := p.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: managedID, Message: "two"}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the answer", func() bool {
		life, err := p.SessionLifecycle(t.Context(), managedID)
		return err == nil && life.Status == db.StatusDone && !life.External
	})
	check()
}

func TestCheckoutInventoryWithoutAUsableGrok(t *testing.T) {
	p := fakeGrok(t, "signed-in")
	bindSession(t, p, `{"directory":"/work","created":7}`)
	p.CLI = filepath.Join(t.TempDir(), "gone")
	if rows, err := p.WorktreeRuntimeSessions(t.Context()); err != nil || len(rows) != 1 {
		t.Fatalf("uninstalled Grok = %+v, %v; want Ocman's own sessions", rows, err)
	}
	if _, err := p.WorktreeRuntimeLifecycle(t.Context(), "done"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("unknown session = %v", err)
	}

	bin := t.TempDir()
	broken := filepath.Join(bin, "grok")
	testutil.WriteScript(t, broken, "#!/bin/sh\nexit 1\n")
	p, err := newPlatform(t.Context(), testConfig(t), broken, acpexec.Options{Command: launchCommand(broken)})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if rows, err := p.WorktreeRuntimeSessions(t.Context()); err == nil {
		t.Fatalf("a Grok that cannot list = %+v, want an error", rows)
	}
	if _, err := p.WorktreeRuntimeLifecycle(t.Context(), managedID); err == nil || errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("lifecycle = %v, want the failure", err)
	}
}

func TestLatestMessageSurvivesASupervisorRestart(t *testing.T) {
	var latest db.Message
	imported := func(t *testing.T, p *Platform) {
		t.Helper()
		bindSession(t, p, `{"directory":"/work","created":7}`)
		snapshot, err := p.HistorySnapshot(t.Context(), managedID)
		if err != nil {
			t.Fatal(err)
		}
		latest = snapshot.Messages[len(snapshot.Messages)-1]
		if err := p.HistoryCommitted(t.Context(), managedID, snapshot); err != nil {
			t.Fatal(err)
		}
	}
	check := func(t *testing.T, p *Platform) {
		t.Helper()
		life, err := p.SessionLifecycle(t.Context(), managedID)
		if err != nil || life.Status != db.StatusDone || life.External || life.LatestMessageID != latest.ID ||
			life.LatestMessageCreated != latest.TimeCreated || life.LatestMessageRole != "assistant" {
			t.Fatalf("lifecycle = %+v, %v; want %s", life, err, latest.ID)
		}
	}
	t.Run("restored", func(t *testing.T) {
		p, control, work := cliPlatform(t, func(p *Platform) { imported(t, p) })
		if _, err := p.EnsureRuntime(t.Context(), work); err != nil {
			t.Fatal(err)
		}
		if live, err := p.LiveLifecycle(t.Context(), managedID); err != nil || live == nil || live.LatestMessageID != "" {
			t.Fatalf("the supervisor reported %+v, %v; want a restored session", live, err)
		}
		loads, err := os.ReadFile(filepath.Join(control, "loads"))
		if err != nil {
			t.Fatal(err)
		}
		check(t, p)
		if after, err := os.ReadFile(filepath.Join(control, "loads")); err != nil || len(after) != len(loads) {
			t.Fatalf("a lifecycle read opened the session: %d loads, then %d, %v", len(loads), len(after), err)
		}
	})
	t.Run("no supervisor", func(t *testing.T) {
		cfg := testConfig(t)
		control := t.TempDir()
		t.Setenv("OCMAN_GROK_TEST_STATE", control)
		addTurn(control, "one")
		if err := os.WriteFile(filepath.Join(control, "cwd"), []byte("/work"), 0o600); err != nil {
			t.Fatal(err)
		}
		imported(t, fakeGrokIn(t, cfg, "signed-in"))
		check(t, fakeGrokIn(t, cfg, "signed-in")) // ocman restarted too
	})
}
