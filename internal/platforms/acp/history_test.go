package acpexec

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
)

func TestHistoryReaderImportsPaginatedListAndFullReplay(t *testing.T) {
	reader := NewHistoryReader(HistoryConfig{
		PlatformID:  "antigravity",
		SourceKey:   "acp:test",
		Name:        "Antigravity",
		Options:     testOptions(t, "history"),
		IdleTimeout: 50 * time.Millisecond,
	})
	t.Cleanup(func() { _ = reader.Close() })

	id, err := reader.HistoryIdentity(t.Context())
	if err != nil || id.Platform != "antigravity" || id.SourceKey != "acp:test" || id.Name != "Antigravity" {
		t.Fatalf("identity = %+v, %v", id, err)
	}

	entries, err := reader.HistoryInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].ID != "ses-1" || entries[1].ID != "ses-2" || entries[0].Version == "" {
		t.Fatalf("entries = %+v", entries)
	}

	snap, err := reader.HistorySnapshot(t.Context(), "ses-1")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Partial || snap.Session.Title != "Investigate Model Picker" || snap.ProjectDirectory != "/workspace" {
		t.Fatalf("snapshot metadata = %+v", snap.Session)
	}
	if len(snap.Messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(snap.Messages))
	}
	// User prompt (1) + Assistant (reasoning + read tool + bash tool + text = 4) = 5 parts
	if len(snap.Parts) != 5 {
		t.Fatalf("parts = %d, want 5", len(snap.Parts))
	}

	var userPart struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(snap.Parts[0].Data, &userPart); err != nil || userPart.Type != "text" || userPart.Text != "investigate model picker" {
		t.Fatalf("user part = %s, %v", snap.Parts[0].Data, err)
	}
	var reasonPart struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(snap.Parts[1].Data, &reasonPart); err != nil || reasonPart.Type != "reasoning" || reasonPart.Text != "Checking files first." {
		t.Fatalf("reasoning part = %s, %v", snap.Parts[1].Data, err)
	}
	var readTool struct {
		Type  string `json:"type"`
		Tool  string `json:"tool"`
		State struct {
			Status string         `json:"status"`
			Input  map[string]any `json:"input"`
			Output string         `json:"output"`
		} `json:"state"`
	}
	if err := json.Unmarshal(snap.Parts[2].Data, &readTool); err != nil || readTool.Type != "tool" || readTool.Tool != "read" ||
		readTool.State.Status != "completed" || readTool.State.Input["filePath"] != "/workspace/a.go" || readTool.State.Output != "package a" {
		t.Fatalf("read tool = %s, %v", snap.Parts[2].Data, err)
	}
	var bashTool struct {
		Tool  string `json:"tool"`
		State struct {
			Status string         `json:"status"`
			Title  string         `json:"title"`
			Input  map[string]any `json:"input"`
			Error  string         `json:"error"`
		} `json:"state"`
	}
	if err := json.Unmarshal(snap.Parts[3].Data, &bashTool); err != nil || bashTool.Tool != "bash" ||
		bashTool.State.Status != "error" || bashTool.State.Title != "Search models" || bashTool.State.Input["command"] != "rg model" || bashTool.State.Error != "exit status 1" {
		t.Fatalf("bash tool = %s, %v", snap.Parts[3].Data, err)
	}
	var answerPart struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(snap.Parts[4].Data, &answerPart); err != nil || answerPart.Type != "text" || answerPart.Text != "Found the issue." {
		t.Fatalf("answer part = %s, %v", snap.Parts[4].Data, err)
	}

	emptySnap, err := reader.HistorySnapshot(t.Context(), "ses-2")
	if err != nil || !emptySnap.Partial || len(emptySnap.Messages) != 0 {
		t.Fatalf("empty snapshot = %+v, %v", emptySnap, err)
	}

	if _, err := reader.HistorySnapshot(t.Context(), "missing"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("missing session = %v, want ErrNotFound", err)
	}

	meta, err := reader.SessionIdentityMetadata(t.Context(), "ses-1")
	if err != nil || meta.Title != "Investigate Model Picker" || meta.Directory != "/workspace" {
		t.Fatalf("metadata = %+v, %v", meta, err)
	}

	// Wait for idle reaper to close the ACP reader process cleanly, then verify it restarts on demand.
	time.Sleep(120 * time.Millisecond)
	reader.mu.Lock()
	reaped := reader.client == nil
	reader.mu.Unlock()
	if !reaped {
		t.Fatal("idle ACP reader client was not reaped")
	}
	if _, err := reader.HistoryInventory(t.Context()); err != nil {
		t.Fatalf("restarted inventory failed: %v", err)
	}
}

func TestHistoryReaderUnsupportedCapabilitiesFailClosed(t *testing.T) {
	for _, mode := range []string{"no-capabilities", "list-only"} {
		t.Run(mode, func(t *testing.T) {
			reader := NewHistoryReader(HistoryConfig{
				PlatformID: "antigravity",
				SourceKey:  "acp:" + mode,
				Name:       "Antigravity",
				Options:    testOptions(t, mode),
			})
			t.Cleanup(func() { _ = reader.Close() })

			_, err := reader.HistoryInventory(t.Context())
			if !errors.Is(err, platforms.ErrHistoryUnavailable) || !errors.Is(err, platforms.ErrUnsupported) {
				t.Fatalf("inventory (%s) = %v, want ErrHistoryUnavailable+ErrUnsupported", mode, err)
			}
		})
	}
}

func TestHistoryReaderRejectsTruncatedPagination(t *testing.T) {
	prev := maxListPages
	maxListPages = 1
	t.Cleanup(func() { maxListPages = prev })

	reader := NewHistoryReader(HistoryConfig{
		PlatformID: "antigravity",
		SourceKey:  "acp:truncated",
		Name:       "Antigravity",
		Options:    testOptions(t, "history"),
	})
	t.Cleanup(func() { _ = reader.Close() })

	if _, err := reader.HistoryInventory(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("truncated pagination = %v, want ErrHistoryUnavailable", err)
	}
}

func TestListAndCloseSessionValidation(t *testing.T) {
	c, err := Start(t.Context(), testOptions(t, "ok"), Handlers{
		Update: func(context.Context, acp.SessionNotification) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	rel := "relative/dir"
	if _, err := c.ListSessions(t.Context(), acp.ListSessionsRequest{Cwd: &rel}); err == nil {
		t.Fatal("expected error for relative cwd in ListSessions")
	}
	if _, err := c.CloseSession(t.Context(), acp.CloseSessionRequest{SessionId: "native-session"}); err != nil {
		t.Fatalf("CloseSession failed: %v", err)
	}
	if _, err := c.DeleteSession(t.Context(), acp.DeleteSessionRequest{SessionId: "native-session"}); err != nil {
		t.Fatalf("DeleteSession failed: %v", err)
	}
}

func TestHistoryReaderDropsClientOnLoadFailure(t *testing.T) {
	reader := NewHistoryReader(HistoryConfig{
		PlatformID:  "antigravity",
		SourceKey:   "acp:load-fail",
		Name:        "Antigravity",
		Options:     testOptions(t, "history-load-error"),
		IdleTimeout: time.Minute,
	})
	t.Cleanup(func() { _ = reader.Close() })

	if _, err := reader.HistoryInventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.HistorySnapshot(t.Context(), "ses-1"); err == nil || !strings.Contains(err.Error(), "could not load test session") {
		t.Fatalf("HistorySnapshot = %v, want the fixture's load error", err)
	}
	reader.mu.Lock()
	cached := reader.client
	reader.mu.Unlock()
	if cached != nil {
		t.Fatal("expected failed LoadSession to drop cached client")
	}
}

func TestHistoryReaderAddsUnlistedSessions(t *testing.T) {
	created := "2026-12-11T15:00:00Z"
	extra := []acp.SessionInfo{{SessionId: "ses-1", Cwd: "/stale"}, {SessionId: "new", Cwd: "/new", UpdatedAt: &created}}
	var failure error
	reader := NewHistoryReader(HistoryConfig{
		PlatformID: "antigravity", SourceKey: "acp:unlisted", Name: "Antigravity", Options: testOptions(t, "history"),
		Unlisted: func() ([]acp.SessionInfo, error) { return extra, failure },
	})
	t.Cleanup(func() { _ = reader.Close() })

	entries, err := reader.HistoryInventory(t.Context())
	if err != nil || len(entries) != 3 || entries[2].ID != "new" {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	if meta, err := reader.SessionIdentityMetadata(t.Context(), "ses-1"); err != nil || meta.Directory != "/workspace" {
		t.Fatalf("the agent's own entry lost: %+v, %v", meta, err)
	}
	if meta, err := reader.SessionIdentityMetadata(t.Context(), "new"); err != nil || meta.Directory != "/new" {
		t.Fatalf("metadata = %+v, %v", meta, err)
	}
	snap, err := reader.HistorySnapshot(t.Context(), "new")
	if err != nil || !snap.Partial || snap.Version != entries[2].Version || snap.Session.TimeCreated != 1797001200000 {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}

	failure = errors.New("unreadable record")
	if entries, err := reader.HistoryInventory(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) || !errors.Is(err, failure) || entries != nil {
		t.Fatalf("inventory without the unlisted sessions = %+v, %v", entries, err)
	}
}

func TestHistoryReaderForgetsMissingSessions(t *testing.T) {
	reader := NewHistoryReader(HistoryConfig{
		PlatformID: "antigravity", SourceKey: "acp:missing", Name: "Antigravity", Options: testOptions(t, "history-load-error"),
		Unlisted: func() ([]acp.SessionInfo, error) { return []acp.SessionInfo{{SessionId: "gone", Cwd: "/work"}}, nil },
		Missing:  func(err error) bool { return strings.Contains(err.Error(), "could not load test session") },
	})
	t.Cleanup(func() { _ = reader.Close() })

	if entries, err := reader.HistoryInventory(t.Context()); err != nil || len(entries) != 3 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	reader.mu.Lock()
	client := reader.client
	reader.mu.Unlock()
	for _, id := range []string{"gone", "gone", "ses-1"} {
		if _, err := reader.HistorySnapshot(t.Context(), id); !errors.Is(err, platforms.ErrNotFound) || errors.Is(err, platforms.ErrHistoryUnavailable) {
			t.Fatalf("snapshot of %s = %v, want ErrNotFound", id, err)
		}
	}
	reader.mu.Lock()
	kept := reader.client == client
	reader.mu.Unlock()
	if !kept {
		t.Fatal("a missing session restarted the agent")
	}
	// Only the agent can say that a session it lists is gone.
	if entries, err := reader.HistoryInventory(t.Context()); err != nil || len(entries) != 2 || entries[0].ID != "ses-1" {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
}

func TestHistoryReaderReapIdleIgnoresStaleGeneration(t *testing.T) {
	reader := NewHistoryReader(HistoryConfig{
		PlatformID:  "antigravity",
		SourceKey:   "acp:stale-reap",
		Name:        "Antigravity",
		Options:     testOptions(t, "history"),
		IdleTimeout: time.Minute,
	})
	t.Cleanup(func() { _ = reader.Close() })

	if _, err := reader.HistoryInventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Simulate an older timer firing after a newer operation rescheduled idle reaping.
	reader.mu.Lock()
	beforeClient := reader.client
	reader.mu.Unlock()
	if beforeClient == nil {
		t.Fatal("expected active client")
	}
	reader.scheduleIdle()
	reader.reapIdle(0)
	reader.mu.Lock()
	afterClient := reader.client
	reader.mu.Unlock()
	if afterClient != beforeClient {
		t.Fatal("stale reapIdle generation killed active client")
	}
}

// Safety checks need the list while the agent is signed out or busy loading.
func TestAgentSessionsNeedsNeitherSignInNorTheReader(t *testing.T) {
	reader := NewHistoryReader(HistoryConfig{
		PlatformID: "antigravity",
		Options:    testOptions(t, "history"),
		Prepare:    func(context.Context, *Client) error { return errors.New("signed out") },
	})
	t.Cleanup(func() { _ = reader.Close() })
	reader.opMu.Lock()
	rows, err := reader.AgentSessions(t.Context())
	reader.opMu.Unlock()
	if err != nil || len(rows) != 2 || rows[0].ID != "ses-1" || rows[0].Directory != "/workspace" || rows[1].ID != "ses-2" {
		t.Fatalf("sessions = %+v, %v", rows, err)
	}
	if _, err := reader.HistoryInventory(t.Context()); !errors.Is(err, ErrHistoryStart) {
		t.Fatalf("inventory = %v, want the sign-in failure", err)
	}
	reader.cfg.Options = testOptions(t, "")
	reader.cfg.Options.Command.Executable = "/nonexistent/agent"
	if _, err := reader.AgentSessions(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("missing agent = %v", err)
	}
}

func TestHistoryReaderChecksASessionBeforeLoadingIt(t *testing.T) {
	held, gone := errors.New("held"), errors.New("gone")
	var refuse error
	reader := NewHistoryReader(HistoryConfig{PlatformID: "test", Options: testOptions(t, "history"),
		Check:   func(string) error { return refuse },
		Busy:    func(err error) bool { return errors.Is(err, held) },
		Missing: func(err error) bool { return errors.Is(err, gone) },
		// Everything after the first update counts as live state.
		End: func(p acp.SessionNotification) bool { return p.Update.UserMessageChunk == nil },
	})
	t.Cleanup(func() { _ = reader.Close() })
	refuse = held
	if _, err := reader.HistorySnapshot(t.Context(), "ses-1"); !errors.Is(err, db.ErrHistoryChanged) {
		t.Fatalf("held session = %v", err)
	}
	refuse = nil
	snap, err := reader.HistorySnapshot(t.Context(), "ses-1")
	if err != nil || len(snap.Messages) != 1 || snap.Session.Title != "Investigate Model Picker" {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}
	refuse = gone
	if _, err := reader.HistorySnapshot(t.Context(), "ses-1"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("missing session = %v", err)
	}
}

func TestHistoryReaderNeverLoadsAnUnlistedSessionThatLoadingWouldCreate(t *testing.T) {
	reader := NewHistoryReader(HistoryConfig{
		PlatformID: "antigravity", SourceKey: "acp:listed", Name: "Antigravity", Options: testOptions(t, "history"), ListedOnly: true,
		Include: func(info acp.SessionInfo) bool { return info.SessionId != "ses-2" },
	})
	t.Cleanup(func() { _ = reader.Close() })

	if entries, err := reader.HistoryInventory(t.Context()); err != nil || len(entries) != 1 || entries[0].ID != "ses-1" {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	if _, err := reader.HistorySnapshot(t.Context(), "ses-2"); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("excluded session = %v, want ErrNotFound", err)
	}
	if snap, err := reader.HistorySnapshot(t.Context(), "ses-1"); err != nil || len(snap.Messages) != 2 {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}
	// Deleted since the inventory. The fake agent would load it anyway.
	reader.mu.Lock()
	reader.sessions["gone"] = acp.SessionInfo{SessionId: "gone", Cwd: "/workspace"}
	reader.mu.Unlock()
	if _, err := reader.HistorySnapshot(t.Context(), "gone"); !errors.Is(err, platforms.ErrNotFound) || errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("deleted session = %v, want ErrNotFound", err)
	}
	if _, cached := reader.cachedInfo("gone"); cached {
		t.Fatal("a deleted session is still remembered")
	}
}

func TestListedSessionStopsAtTheFirstMatch(t *testing.T) {
	c, err := Start(t.Context(), testOptions(t, "history-list-breaks"), Handlers{Update: func(context.Context, acp.SessionNotification) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if info, err := c.ListedSession(t.Context(), "ses-1", "/workspace"); err != nil || info.SessionId != "ses-1" {
		t.Fatalf("listed session = %+v, %v", info, err)
	}
	if _, err := c.ListedSession(t.Context(), "ses-2", "/workspace"); err == nil || errors.Is(err, ErrSessionNotListed) {
		t.Fatalf("an incomplete list = %v, want its error", err)
	}
}
