package antigravity

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

// A store that has recorded conversations but has no readable summary index
// is incomplete, not empty: an empty inventory would let ingestion delete
// every session it imported from that store.
func TestHistoryInventoryFailsClosedWithoutSummaryIndex(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, p *Platform, external string)
	}{
		{"standalone transcripts", func(t *testing.T, p *Platform, external string) {
			seedConversation(t, external, standaloneID, "Standalone")
			removeSummary(t, external)
		}},
		{"managed transcripts", func(t *testing.T, p *Platform, _ string) {
			seedConversation(t, p.runtime.root, managedID, "Managed")
			removeSummary(t, p.runtime.root)
		}},
		{"managed binding", func(t *testing.T, p *Platform, _ string) {
			bindTestConversation(t, p)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, external := newTestPlatform(t)
			tc.setup(t, p, external)
			if rows, err := p.HistoryInventory(t.Context()); !errors.Is(err, platforms.ErrHistoryUnavailable) {
				t.Fatalf("inventory without summary index: %+v %v", rows, err)
			}
		})
	}
}

// The supervisor creates its lock and temporary binding files before any
// session exists. They are not evidence of recorded history.
func TestSupervisorFilesDoNotHideFreshHistory(t *testing.T) {
	p, external := newTestPlatform(t)
	dir := filepath.Join(p.runtime.stateDir, fmt.Sprintf("managed-%x", sha256.Sum256([]byte(p.runtime.root))))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"lock", ".binding-123"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	seedConversation(t, external, standaloneID, "Standalone")
	if rows, err := p.HistoryInventory(t.Context()); err != nil || len(rows) != 1 || rows[0].ID != standaloneID {
		t.Fatalf("inventory with only supervisor files: %+v %v", rows, err)
	}
}

func removeSummary(t *testing.T, root string) {
	t.Helper()
	if err := os.Remove(filepath.Join(root, "conversation_summaries.db")); err != nil {
		t.Fatal(err)
	}
}

func TestCloseRemovesPrivateSummaryCopies(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	copies := func() []string {
		matches, err := filepath.Glob(filepath.Join(tmp, "ocman-antigravity-index-*"))
		if err != nil {
			t.Fatal(err)
		}
		return matches
	}
	p, external := newTestPlatform(t)
	seedConversation(t, external, standaloneID, "Standalone")
	seedConversation(t, p.runtime.root, managedID, "Managed")
	if rows, err := p.HistoryInventory(t.Context()); err != nil || len(rows) != 2 {
		t.Fatalf("inventory: %+v %v", rows, err)
	}
	if n := len(copies()); n != 2 {
		t.Fatalf("expected a private copy per store, found %d", n)
	}
	p.Close()
	if left := copies(); len(left) != 0 {
		t.Fatalf("private summary copies left after Close: %v", left)
	}

	root := filepath.Join(t.TempDir(), "standalone")
	seedConversation(t, root, standaloneID, "Standalone")
	standalone, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := standalone.HistoryInventory(t.Context()); err != nil || len(copies()) != 1 {
		t.Fatalf("standalone inventory: %v %v", copies(), err)
	}
	standalone.Close()
	if left := copies(); len(left) != 0 {
		t.Fatalf("standalone copy left after Close: %v", left)
	}
}

// A cold lifecycle read needs only the newest message, so it must not read
// (and fail on) earlier transcript records.
func TestColdLifecycleReadsOnlyTheTranscriptTail(t *testing.T) {
	p, external := newTestPlatform(t)
	seedConversation(t, external, standaloneID, "Standalone")
	path := filepath.Join(external, "brain", standaloneID, ".system_generated", "logs", "transcript.jsonl")
	tail := `{"step_index":1,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-08T15:46:29Z","content":"Again"}`
	if err := os.WriteFile(path, []byte("not a transcript record\n"+tail+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.HistorySnapshot(t.Context(), standaloneID); err == nil {
		t.Fatal("a full read accepted the damaged record")
	}
	life, err := p.SessionLifecycle(t.Context(), standaloneID)
	if err != nil || !life.ReadOnly || life.LatestMessageRole != "user" || life.LatestMessageID != standaloneID+":step:1" {
		t.Fatalf("cold lifecycle: %+v %v", life, err)
	}
}
