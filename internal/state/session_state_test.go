package state

import (
	"testing"
	"time"
)

func TestSessionStateForPointLookup(t *testing.T) {
	d, err := Open(t.TempDir() + "/state.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	ctx := t.Context()
	// Empty state returns zero values.
	got, err := d.SessionStateFor(ctx, "opencode", "ses_1", ProjectKey{RemoteID: "local", Root: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Archived || got.HasSeen || got.Pinned || got.ProjectArchived || got.SnoozedUntil != 0 {
		t.Fatalf("expected zero state, got %+v", got)
	}

	// Populate archive, seen, pin, and project archive.
	if err := d.ArchiveSession(ctx, "opencode", "ses_1", 1000); err != nil {
		t.Fatal(err)
	}
	if err := d.MarkSessionSeen(ctx, "opencode", "ses_1", 2000, true); err != nil {
		t.Fatal(err)
	}
	if err := d.PinSession(ctx, "opencode", "ses_1"); err != nil {
		t.Fatal(err)
	}
	if err := d.ArchiveProject(ctx, "local", "/repo"); err != nil {
		t.Fatal(err)
	}

	got, err = d.SessionStateFor(ctx, "opencode", "ses_1", ProjectKey{RemoteID: "local", Root: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Archived || got.ArchivedAtUpdate != 1000 {
		t.Fatalf("archived = (%v, %d), want (true, 1000)", got.Archived, got.ArchivedAtUpdate)
	}
	if !got.HasSeen || got.Seen.TimeUpdated != 2000 || !got.Seen.Interrupted {
		t.Fatalf("seen = (%v, %+v), want (true, {2000 true})", got.HasSeen, got.Seen)
	}
	if !got.Pinned || got.PinnedAt == 0 {
		t.Fatalf("pinned = (%v, %d), want (true, >0)", got.Pinned, got.PinnedAt)
	}
	if !got.ProjectArchived || got.ProjectArchivedAt == 0 {
		t.Fatalf("projectArchived = (%v, %d), want (true, >0)", got.ProjectArchived, got.ProjectArchivedAt)
	}

	// Snooze overrides archived_session row with snoozed_until > 0.
	until := time.Now().Add(time.Hour).UnixMilli()
	if err := d.SnoozeSession(ctx, "opencode", "ses_1", until); err != nil {
		t.Fatal(err)
	}
	got, err = d.SessionStateFor(ctx, "opencode", "ses_1", ProjectKey{RemoteID: "local", Root: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if got.SnoozedUntil != until {
		t.Fatalf("snoozedUntil = %d, want %d", got.SnoozedUntil, until)
	}
}
