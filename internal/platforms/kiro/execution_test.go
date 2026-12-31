package kiro

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionfailure"
)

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

// follow reads a session as an open browser does.
func follow(t *testing.T, p *Platform, id string) *stream {
	t.Helper()
	events := &stream{}
	background(t, func(ctx context.Context) { _ = p.ProxyEvents(ctx, id, events, func() {}) })
	return events
}

// watch consumes the events of all sessions as ocman does, which records
// pending requests. It returns the reasons of failed turns.
func watch(t *testing.T, p *Platform) *stream {
	t.Helper()
	events := &stream{}
	p.SetSessionEventSink(platforms.SessionEventSink{OnTurnFailure: func(_ context.Context, _ string, f sessionfailure.Failure) error {
		_, err := fmt.Fprintln(events, f.SessionID, f.Message)
		return err
	}})
	background(t, func(ctx context.Context) {
		for ctx.Err() == nil {
			_ = p.WatchEvents(ctx)
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Millisecond):
			}
		}
	})
	return events
}

func background(t *testing.T, run func(context.Context)) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

func status(t *testing.T, p *Platform, id string) platforms.SessionLifecycle {
	t.Helper()
	life, err := p.SessionLifecycle(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return *life
}

func send(t *testing.T, p *Platform, id, text, model string) {
	t.Helper()
	if err := p.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: text, Model: model}); err != nil {
		t.Fatal(err)
	}
}

func messageIDs(t *testing.T, p *Platform, id string) (ids []string) {
	t.Helper()
	snapshot, err := p.HistorySnapshot(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range snapshot.Messages {
		ids = append(ids, m.ID)
	}
	return ids
}

func TestRunsASessionWithPermissionsAndStop(t *testing.T) {
	p, store := runningPlatform(t)
	ctx, dir := t.Context(), t.TempDir()
	created, err := p.CreateSession(ctx, platforms.CreateSessionRequest{Directory: dir})
	if err != nil || created.ID != newID {
		t.Fatalf("create = %+v, %v", created, err)
	}
	if servers := store.read("servers"); !strings.HasPrefix(servers, "[") {
		t.Fatalf("MCP servers = %q", servers)
	}
	watch(t, p)
	events := follow(t, p, newID)
	finished := func(want db.SessionStatus, latest int) {
		t.Helper()
		eventually(t, string(want), func() bool {
			life := status(t, p, newID)
			return life.Status == want && life.LatestMessageID == fmt.Sprintf("%s:acp:%d", newID, latest)
		})
	}

	send(t, p, newID, "hi", "kiro/claude-sonnet")
	finished(db.StatusDone, 1)
	if got := store.lines("config"); len(got) != 1 || got[0] != "model=claude-sonnet" {
		t.Fatalf("configured %q", got)
	}
	// The answers Kiro stores as two messages are one, live and imported.
	if ids := messageIDs(t, p, newID); len(ids) != 2 || !strings.Contains(events.String(), ids[1]) {
		t.Fatalf("imported %q", ids)
	}

	send(t, p, newID, "ask", "")
	var asked []platforms.LivePrompt
	eventually(t, "the permission request", func() bool {
		asked, err = p.ListPermissions(ctx, newID)
		return err == nil && len(asked) == 1
	})
	if asked[0]["permission"] != "bash" {
		t.Fatalf("permission = %+v", asked[0])
	}
	if err := p.RespondPermission(ctx, platforms.RespondPermissionRequest{SessionID: newID, PermissionID: asked[0]["id"].(string), Reply: "once"}); err != nil {
		t.Fatal(err)
	}
	finished(db.StatusDone, 3)
	if got := store.lines("replies"); len(got) != 1 || got[0] != "accept" {
		t.Fatalf("answered %q", got)
	}

	send(t, p, newID, "wait", "")
	eventually(t, "the running turn", func() bool { return strings.Contains(events.String(), "working") })
	if err := p.Abort(ctx, platforms.AbortRequest{SessionID: newID}); err != nil {
		t.Fatal(err)
	}
	finished(db.StatusInterrupted, 5)
}

func TestTheFirstMessageContinuesACLISession(t *testing.T) {
	p, store := runningPlatform(t)
	dir := t.TempDir()
	store.set(cliID+".cwd", dir)
	store.add(cliID+".turns", "one")

	if life := status(t, p, cliID); life.ReadOnly || !life.External {
		t.Fatalf("lifecycle = %+v", life)
	}
	if ids := messageIDs(t, p, cliID); len(ids) != 2 {
		t.Fatalf("imported %q", ids)
	}
	if managed, err := p.Managed(cliID); err != nil || managed || p.Current() != nil {
		t.Fatalf("reading claimed the session: %v, %v", managed, err)
	}
	automatic := platforms.SendMessageRequest{SessionID: cliID, Message: "two", Automatic: true}
	if err := p.SendMessage(t.Context(), automatic); !errors.Is(err, platforms.ErrUserMustContinue) {
		t.Fatalf("automatic send = %v", err)
	}
	if managed, err := p.Managed(cliID); err != nil || managed {
		t.Fatalf("an automatic message claimed the session: %v, %v", managed, err)
	}
	send(t, p, cliID, "two", "")
	eventually(t, "the answer", func() bool {
		life := status(t, p, cliID)
		return life.Status == db.StatusDone && life.LatestMessageID == cliID+":acp:3"
	})
	if managed, err := p.Managed(cliID); err != nil || !managed || status(t, p, cliID).External {
		t.Fatalf("managed = %v, %v", managed, err)
	}
	if row, err := p.WorktreeRuntimeLifecycle(t.Context(), cliID); err != nil || row.Directory != dir {
		t.Fatalf("checkout = %+v, %v", row, err)
	}
	store.add(cliID+".turns", "three") // back in the CLI
	if ids := messageIDs(t, p, cliID); len(ids) != 6 || ids[3] != cliID+":acp:3" {
		t.Fatalf("imported %q", ids)
	}
}

// Unlike the load, Kiro refuses the prompt to a session that another program
// holds, so the turn itself fails and can be repeated.
func TestASessionOpenElsewhereFailsTheTurnWithTheReason(t *testing.T) {
	p, store := runningPlatform(t)
	store.set(cliID+".cwd", t.TempDir())
	store.add(cliID+".turns", "one")
	store.set("held", "")
	if ids := messageIDs(t, p, cliID); len(ids) != 2 {
		t.Fatalf("a held session was not imported: %q", ids)
	}
	reasons := watch(t, p)
	send(t, p, cliID, "two", "")
	eventually(t, "the refusal", func() bool {
		return status(t, p, cliID).Status == db.StatusError && strings.HasPrefix(reasons.String(), cliID+" This session is open in another Kiro program")
	})
	if strings.Contains(reasons.String(), "pid 7") {
		t.Fatal("showed Kiro's own text")
	}
	if err := os.Remove(store.path("held")); err != nil {
		t.Fatal(err)
	}
	send(t, p, cliID, "two", "")
	eventually(t, "the answer", func() bool { return status(t, p, cliID).Status == db.StatusDone })
	if ids := messageIDs(t, p, cliID); len(ids) != 4 {
		t.Fatalf("imported %q", ids)
	}
}

func TestASessionDeletedInKiroIsNotRecreated(t *testing.T) {
	p, store := runningPlatform(t)
	ctx, dir := t.Context(), t.TempDir()
	message := func(id string) error {
		return p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: id, Message: "two"})
	}
	var refused *platforms.UpstreamError
	if err := message(cliID); !errors.As(err, &refused) || !strings.Contains(refused.Message, "no longer exists in Kiro") {
		t.Fatalf("unknown session = %v", err)
	}
	store.set(cliID+".cwd", dir)
	if _, err := p.HistoryInventory(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(store.path(cliID + ".cwd")); err != nil {
		t.Fatal(err)
	}
	// The reader still remembers the session, and so would claim it.
	if err := message(cliID); !errors.As(err, &refused) || !strings.Contains(refused.Message, "no longer exists in Kiro") {
		t.Fatalf("deleted session = %v", err)
	}
	if _, err := p.HistorySnapshot(ctx, cliID); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("snapshot = %v", err)
	}
	if managed, err := p.Managed(cliID); err != nil || managed || store.has("recreated") {
		t.Fatalf("managed = %v, %v; recreated %q", managed, err, store.read("recreated"))
	}
}

// A restarted supervisor knows no messages, and asking Kiro means opening the
// session.
func TestLatestMessageIsKeptFromTheImport(t *testing.T) {
	store, cfg := newStore(t), testConfig(t)
	store.set(newID+".cwd", "/work")
	store.add(newID+".turns", "one")
	p := fakeKiro(t, cfg)
	bindSession(t, p, `{"directory":"/work","created":7}`)
	snapshot, err := p.HistorySnapshot(t.Context(), newID)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.HistoryCommitted(t.Context(), newID, snapshot); err != nil {
		t.Fatal(err)
	}
	latest := snapshot.Messages[len(snapshot.Messages)-1]
	life := status(t, fakeKiro(t, cfg), newID)
	if life.Status != db.StatusDone || life.External || life.LatestMessageID != latest.ID ||
		life.LatestMessageCreated != latest.TimeCreated || life.LatestMessageRole != "assistant" {
		t.Fatalf("lifecycle = %+v, want %s", life, latest.ID)
	}
}
