package codextransport

import (
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
)

func TestPendingCodexTitleExpiresAfterInactivity(t *testing.T) {
	h := &history{}
	now := time.Unix(100000, 0)
	h.rememberTitleAt("active", "Active review", now)
	h.rememberTitleAt("abandoned", "Abandoned review", now)
	active := &codexappserver.Thread{ID: "active", Preview: "Active prompt"}
	if got := h.sessionTitleAt(active, now.Add(23*time.Hour)); got != "Active review" {
		t.Fatalf("active title = %q", got)
	}
	h.rememberTitleAt("new", "New review", now.Add(25*time.Hour))
	if _, exists := h.pendingTitles["abandoned"]; exists {
		t.Fatal("creation did not prune the abandoned title before it was read")
	}
	abandoned := &codexappserver.Thread{ID: "abandoned", Preview: "Abandoned prompt"}
	if got := h.sessionTitleAt(abandoned, now.Add(25*time.Hour)); got != "Abandoned prompt" {
		t.Fatalf("expired title = %q", got)
	}
	if got := h.sessionTitleAt(active, now.Add(25*time.Hour)); got != "Active review" {
		t.Fatalf("recently observed title = %q", got)
	}
	if got := h.sessionTitleAt(active, now.Add(50*time.Hour)); got != "Active prompt" {
		t.Fatalf("title after inactivity without another creation = %q", got)
	}
}

func TestCodexHistoryKeepsRequestedTitleBeforeNativeRename(t *testing.T) {
	ctx := t.Context()
	p := newRig(t).platform(ctx)
	const title = "plugin:reviewer:review:42"
	created, err := p.CreateSession(ctx, platforms.CreateSessionRequest{Directory: "/repo", Title: title})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := p.HistoryDelta(ctx, created.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := snapshot.Session.Title; got != title {
		t.Fatalf("title before native rename = %q, want %q", got, title)
	}
	const renamed = "Manually renamed review"
	if err := p.RenameSession(ctx, platforms.RenameSessionRequest{SessionID: created.ID, Title: renamed}); err != nil {
		t.Fatal(err)
	}
	metadata, err := p.SessionIdentityMetadata(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if metadata.Title != renamed {
		t.Fatalf("title after native rename = %q, want %q", metadata.Title, renamed)
	}
}
