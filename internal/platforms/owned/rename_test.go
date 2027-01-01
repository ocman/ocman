package owned

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
)

type renamePlatform struct {
	*nativePlatform
	err    error
	rename func(title string)
}

func (p *renamePlatform) RenameSession(_ context.Context, req platforms.RenameSessionRequest) error {
	if p.rename != nil {
		p.rename(req.Title)
	}
	return p.err
}

// A running turn can postpone ingestion, so the list must not wait for it.
func TestRenameIsReadableBeforeIngestion(t *testing.T) {
	failed := errors.New("rename failed")
	for _, tc := range []struct {
		name, want string
		auto       bool
		err        error
	}{
		{name: "manual", want: "Mine"},
		// The platform may have kept the user's title, so only it knows the result.
		{name: "automatic", auto: true},
		{name: "failed", err: failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, native, _ := fixture(t)
			publish(t, a, native.rows...)
			a.native = &renamePlatform{nativePlatform: native, err: tc.err}
			var notified []string
			a.historyNotify = func(id string) { notified = append(notified, id) }
			rows, err := a.Sessions(t.Context(), "", 0)
			if err != nil || len(rows) != 1 {
				t.Fatalf("sessions = %+v %v", rows, err)
			}
			id := rows[0].ID
			err = a.RenameSession(t.Context(), platforms.RenameSessionRequest{SessionID: id, Title: "  Mine ", OnlyIfUntitled: tc.auto})
			if !errors.Is(err, tc.err) {
				t.Fatalf("rename error = %v, want %v", err, tc.err)
			}
			rows, err = a.Sessions(t.Context(), "", 0)
			if err != nil || len(rows) != 1 || rows[0].Title != tc.want || rows[0].Directory != "/repo" {
				t.Fatalf("sessions = %+v %v, want title %q", rows, err, tc.want)
			}
			if want := tc.err == nil; (len(notified) == 1 && notified[0] == id) != want {
				t.Fatalf("ingestion notified for %v, want %v", notified, want)
			}
		})
	}
}

func renameFixture(t *testing.T) (*Adapter, *renamePlatform, string) {
	t.Helper()
	a, native, _ := fixture(t)
	publish(t, a, native.rows...)
	p := &renamePlatform{nativePlatform: native}
	a.native = p
	rows, err := a.Sessions(t.Context(), "", 0)
	if err != nil || len(rows) != 1 {
		t.Fatalf("sessions = %+v %v", rows, err)
	}
	return a, p, rows[0].ID
}

func storedTitle(t *testing.T, a *Adapter, id string) string {
	t.Helper()
	row, err := a.SessionMetadata(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return row.Title
}

func TestOverlappingRenamesKeepPlatformOrder(t *testing.T) {
	a, p, id := renameFixture(t)
	accepted, release := make(chan struct{}), make(chan struct{})
	p.rename = func(title string) {
		if title == "First" {
			close(accepted)
			<-release
		}
	}
	rename := func(title string) chan error {
		done := make(chan error, 1)
		go func() {
			done <- a.RenameSession(t.Context(), platforms.RenameSessionRequest{SessionID: id, Title: title})
		}()
		return done
	}
	first := rename("First")
	<-accepted
	second := rename("Second")
	// Unordered, the second rename finishes here and the first then overwrites it.
	var secondErr error
	finished := false
	select {
	case secondErr = <-second:
		finished = true
	case <-time.After(200 * time.Millisecond):
	}
	// A caller that gives up must not wait for the rename in progress.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := a.RenameSession(ctx, platforms.RenameSessionRequest{SessionID: id, Title: "Canceled"}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled rename = %v", err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if !finished {
		secondErr = <-second
	}
	if secondErr != nil {
		t.Fatal(secondErr)
	}
	if got := storedTitle(t, a, id); got != "Second" {
		t.Fatalf("stored title = %q, want the last accepted rename", got)
	}
}

// The platform can be renamed outside ocman, and that title imported, before
// an accepted rename is stored.
func TestRenameKeepsTitleImportedMeanwhile(t *testing.T) {
	a, p, id := renameFixture(t)
	var notified []string
	a.historyNotify = func(id string) { notified = append(notified, id) }
	p.rename = func(string) { commitTitle(t, a, id, "Newer") }
	if err := a.RenameSession(t.Context(), platforms.RenameSessionRequest{SessionID: id, Title: "Older"}); err != nil {
		t.Fatal(err)
	}
	if got := storedTitle(t, a, id); got != "Newer" {
		t.Fatalf("stored title = %q, want the imported one", got)
	}
	if len(notified) != 1 {
		t.Fatalf("ingestion notified %d times, want 1 to confirm the title", len(notified))
	}
}

func commitTitle(t *testing.T, a *Adapter, id, title string) {
	t.Helper()
	key, err := a.storedKey(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.history.SessionState(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	s.Title = title
	if _, err := a.history.Commit(t.Context(), statev2.Batch{Session: s, ExpectedRevision: s.Revision}); err != nil {
		t.Fatal(err)
	}
}
