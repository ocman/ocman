package junie

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/mcpauth"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
)

// runningPlatform is a platform with a running supervisor.
func runningPlatform(t *testing.T) (*Platform, Config) {
	t.Helper()
	bin, cfg := t.TempDir(), testConfig(t)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("JUNIE_HOME", "/stale") // the tmux server's environment can be old
	testutil.WriteScript(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nexit 0\n")
	p := fakeJunie(t, cfg)
	p.Slot.Wait() // startup recovery ran before the supervisor was recorded

	if err := os.WriteFile(mcpauth.TokenPath(cfg.DataDir), []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(testutil.ShortTempDir(t, "jns-"), "s")
	args := slices.Concat([]string{"--socket", socket, "--spool", cfg.DataDir, "--repo", cfg.DataDir},
		providerCommand().Args(p.CLI, cfg.Root, p.StateDir), acpexec.OwnerArgs("127.0.0.1:1", cfg.DataDir))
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
		RuntimeID: fmt.Sprintf("junie-test-%x-run", identity[:3]), Endpoint: "unix://" + socket, Kind: ocruntime.KindProviderTmux,
	}); err != nil {
		t.Fatal(err)
	}
	return p, cfg
}

func waitStatus(t *testing.T, p *Platform, want db.SessionStatus) *platforms.SessionLifecycle {
	t.Helper()
	var life *platforms.SessionLifecycle
	eventually(t, "status "+string(want), func() bool {
		var err error
		life, err = p.SessionLifecycle(t.Context(), managedID)
		return err == nil && life.Status == want
	})
	return life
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

func TestRunsASessionInTheUsersJunieHome(t *testing.T) {
	if RunProviderCommand([]string{"provider", "grok"}) || RunProviderCommand(nil) {
		t.Fatal("Junie claimed an unrelated command")
	}
	p, cfg := runningPlatform(t)
	work := t.TempDir()
	created, err := p.CreateSession(t.Context(), platforms.CreateSessionRequest{Directory: work,
		Creation: &platforms.CreationIdentity{SessionID: "draft", Model: "junie/v1:6:custom:custom:team/mini", Reasoning: "low"}})
	if err != nil || created.ID != managedID {
		t.Fatalf("create = %+v, %v", created, err)
	}
	if err := send(t, p, "one"); err != nil {
		t.Fatal(err)
	}
	if life := waitStatus(t, p, db.StatusDone); life.External || life.ReadOnly || life.LatestMessageID != managedID+":acp:1" {
		t.Fatalf("finished turn = %+v", life)
	}
	if got := lines(t, cfg.Root, "config"); !slices.Equal(got, []string{"model=v1:6:custom:custom:team/mini", "effort=low"}) {
		t.Fatalf("configured %q", got)
	}
	if err := p.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: managedID, Message: "two", Model: "junie/v1:6:custom:custom:pro", Reasoning: "high"}); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, p, db.StatusDone)
	if got := lines(t, cfg.Root, "config"); !slices.Equal(got[2:], []string{"model=v1:6:custom:custom:pro", "effort=high"}) {
		t.Fatalf("configured %q", got)
	}
	if err := p.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: managedID, Message: "three", Model: "junie/unknown"}); err == nil {
		t.Fatal("sent with an unknown model")
	}
	if ids := messageIDs(t, p); len(ids) != 4 || ids[3] != managedID+":acp:3" {
		t.Fatalf("imported %q", ids)
	}
	if got := lines(t, cfg.Root, "args"); !slices.Contains(got, "--acp=true --skip-update-check --trust-project") {
		t.Fatalf("started with %q", got)
	}
	// Turns get ocman's tools; reading the history does not.
	if got := lines(t, cfg.Root, "servers"); len(got) == 0 || got[0] != "ocman" || len(got) >= len(lines(t, cfg.Root, "loads")) {
		t.Fatalf("MCP servers = %q", got)
	}
}

func TestSignedOutJunieSaysHowToSignIn(t *testing.T) {
	p, cfg := runningPlatform(t)
	if err := os.WriteFile(filepath.Join(cfg.Root, "signed-out"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.CreateSession(t.Context(), platforms.CreateSessionRequest{Directory: t.TempDir()}); err == nil || !strings.Contains(err.Error(), signInMessage) {
		t.Fatalf("create = %v", err)
	}
}

func TestStoppingAskingAndFailing(t *testing.T) {
	p, cfg := runningPlatform(t)
	addSession(t, cfg.Root, managedID, t.TempDir())

	if err := send(t, p, "wait"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, p, db.StatusBusy)
	eventually(t, "the turn to stop", func() bool {
		life, err := p.SessionLifecycle(t.Context(), managedID)
		return errors.Join(err, p.Abort(t.Context(), platforms.AbortRequest{SessionID: managedID})) == nil && life.Status == db.StatusInterrupted
	})

	if err := send(t, p, "touch"); err != nil {
		t.Fatal(err)
	}
	var request string
	eventually(t, "the permission request", func() bool {
		prompts, err := p.RefreshPermissions(t.Context(), managedID)
		if err == nil && len(prompts) == 1 {
			request, _ = prompts[0]["id"].(string)
		}
		return request != ""
	})
	if err := p.RespondPermission(t.Context(), platforms.RespondPermissionRequest{SessionID: managedID, PermissionID: request, Reply: "once"}); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, p, db.StatusDone)

	open, closeStream := context.WithCancel(t.Context())
	defer closeStream()
	var events stream
	go func() { _ = p.ProxyEvents(open, managedID, &events, func() {}) }()
	eventually(t, "the event stream", func() bool { return events.String() != "" })
	if err := send(t, p, "fail"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, p, db.StatusError)
	eventually(t, "the reason", func() bool {
		return strings.Contains(events.String(), `"message":"The API key was rejected. Check your account."`)
	})
}

func TestTheFirstMessageContinuesACLISession(t *testing.T) {
	p, cfg := runningPlatform(t)
	work := t.TempDir()
	addSession(t, cfg.Root, managedID, work)
	if life, err := p.SessionLifecycle(t.Context(), managedID); err != nil || life.ReadOnly || !life.External {
		t.Fatalf("lifecycle = %+v, %v", life, err)
	}
	checkManaged := func(want bool) {
		t.Helper()
		if managed, err := p.Managed(managedID); err != nil || managed != want {
			t.Fatalf("managed = %v, %v; want %v", managed, err, want)
		}
	}

	if err := p.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: managedID, Message: "automatic", Automatic: true}); !errors.Is(err, platforms.ErrUserMustContinue) {
		t.Fatalf("automatic send = %v", err)
	}
	checkManaged(false)
	// Ocman checks the worktree of a session that only Junie knows.
	if rows, err := p.WorktreeRuntimeSessions(t.Context()); err != nil || len(rows) != 1 || rows[0].ID != managedID || rows[0].Directory != work {
		t.Fatalf("checkout inventory = %+v, %v", rows, err)
	}

	entry := holdSession(t, cfg.Root, managedID, os.Getpid(), time.Now())
	if err := send(t, p, "refused"); !errors.Is(err, platforms.ErrBusy) || !strings.Contains(err.Error(), "open in another Junie program") {
		t.Fatalf("send to an open session = %v", err)
	}
	checkManaged(false)
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if err := send(t, p, "two"); err != nil {
		t.Fatal(err)
	}
	if life := waitStatus(t, p, db.StatusDone); life.External || life.LatestMessageID != managedID+":acp:3" {
		t.Fatalf("claimed lifecycle = %+v", life)
	}
	checkManaged(true)
	if row, err := p.WorktreeRuntimeLifecycle(t.Context(), managedID); err != nil || row.Directory != work {
		t.Fatalf("checkout = %+v, %v", row, err)
	}

	// The user continues in the CLI, which ocman imports, and comes back.
	addTurn(cfg.Root, managedID, "three")
	if ids := messageIDs(t, p); len(ids) != 6 || ids[3] != managedID+":acp:3" {
		t.Fatalf("imported %q", ids)
	}
	if err := os.RemoveAll(filepath.Join(cfg.Root, "sessions", managedID)); err != nil {
		t.Fatal(err)
	}
	var refused *platforms.UpstreamError
	if err := send(t, p, "four"); !errors.As(err, &refused) || !strings.Contains(refused.Message, "no longer exists in Junie") {
		t.Fatalf("send to a deleted session = %v", err)
	}
}

// Junie refuses a prompt until it has found its models, also without a choice.
func TestATurnWaitsForTheModels(t *testing.T) {
	p, cfg := runningPlatform(t)
	if _, err := p.CreateSession(t.Context(), platforms.CreateSessionRequest{Directory: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if err := send(t, p, "one"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, p, db.StatusDone)
	if got := lines(t, cfg.Root, "config"); len(got) != 0 {
		t.Fatalf("configured %q without a choice", got)
	}
	// Without any model, Junie itself answers.
	if err := os.WriteFile(filepath.Join(cfg.Root, "no-models"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := send(t, p, "two"); err != nil {
		t.Fatal(err)
	}
	waitStatus(t, p, db.StatusError)
}
