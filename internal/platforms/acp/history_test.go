package acpexec

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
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
}

func TestHistoryReaderDropsClientOnLoadFailure(t *testing.T) {
	reader := NewHistoryReader(HistoryConfig{
		PlatformID:  "antigravity",
		SourceKey:   "acp:load-fail",
		Name:        "Antigravity",
		Options:     testOptions(t, "history"),
		IdleTimeout: time.Minute,
	})
	t.Cleanup(func() { _ = reader.Close() })

	if _, err := reader.HistoryInventory(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Cancel context before LoadSession to force a LoadSession failure.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := reader.HistorySnapshot(ctx, "ses-1"); err == nil {
		t.Fatal("expected error from cancelled HistorySnapshot")
	}
	reader.mu.Lock()
	cached := reader.client
	reader.mu.Unlock()
	if cached != nil {
		t.Fatal("expected failed LoadSession to drop cached client")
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
