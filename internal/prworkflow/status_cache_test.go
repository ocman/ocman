package prworkflow

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/forge"
)

func TestLinkedPRStatusCacheTracksChangesAndStopsCheckingMerged(t *testing.T) {
	x := ownerFixture(t)
	x.link(t)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	x.m.d.Now = func() time.Time { return now }
	first := now
	before := x.f.reads

	assertRow := func(wantStatus string, changed time.Time, next *time.Time) {
		t.Helper()
		var status string
		var last int64
		var due sql.NullInt64
		err := x.m.d.DB.ReadOnlySQL().QueryRowContext(t.Context(), `SELECT status, last_changed_at, next_check_at
			FROM pr_status_cache WHERE url = ?`, x.f.pr.URL).Scan(&status, &last, &due)
		if err != nil || status != wantStatus || last != changed.UnixMilli() || due.Valid != (next != nil) || (next != nil && due.Int64 != next.UnixMilli()) {
			t.Fatalf("cached status=%q changed=%d next=%+v err=%v", status, last, due, err)
		}
	}
	for i, status := range []string{"open", "open", "closed", "open", "merged"} {
		x.f.pr.Status = status
		got := readSidebar(t, x).PullRequests[0]
		if got.PR.Status != status || got.Stale || got.MetadataUnavailable || x.f.reads != before+i+1 {
			t.Fatalf("status %q: got %+v after %d forge reads", status, got, x.f.reads-before)
		}
		if status == "merged" {
			assertRow(status, now, nil)
			break
		}
		changed := now
		if i == 1 {
			changed = first
		}
		next := now.Add(time.Minute)
		assertRow(status, changed, &next)
		now = next
	}

	mergedAt := now
	before = x.f.reads
	now = now.Add(24 * time.Hour)
	x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return nil, false }
	x.m = New(x.m.d)
	if got := readSidebar(t, x).PullRequests[0]; got.PR.Status != "merged" || got.Stale || got.MetadataUnavailable {
		t.Fatalf("restart lost confirmed merge: %+v", got)
	}
	for _, query := range []string{"", "?refresh=true", "?sidebar=1&refresh=true", "?sidebar=1&revalidate=true"} {
		w := x.request(t, "pull-requests"+query, "", http.StatusOK)
		if !strings.Contains(w.Body.String(), `"status":"merged"`) || strings.Contains(w.Body.String(), `"metadataUnavailable":true`) {
			t.Fatalf("refresh lost confirmed merge: %s", w.Body)
		}
	}
	if x.f.reads != before {
		t.Fatalf("confirmed merge was rechecked %d times", x.f.reads-before)
	}
	assertRow("merged", mergedAt, nil)
}

type notifyStatusForge struct {
	*fakeForge
	observed chan struct{}
}

func (f notifyStatusForge) LookupPR(ctx context.Context, repo string, number int) (forge.PR, error) {
	pr, err := f.fakeForge.LookupPR(ctx, repo, number)
	f.observed <- struct{}{}
	return pr, err
}

func TestLinkedPRMergePersistsWhenWriterIsBusy(t *testing.T) {
	x := ownerFixture(t)
	x.link(t)
	writer, err := x.m.d.DB.SQL().Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	x.f.pr.Status = "merged"
	before := x.f.reads
	f := notifyStatusForge{x.f, make(chan struct{}, 2)}
	x.m.d.ResolveForge = func(forge.Remote) (forge.Forge, bool) { return f, true }
	released := make(chan error, 1)
	go func() {
		select {
		case <-f.observed:
			// Hold the writer beyond the opportunistic write deadline.
			<-time.After(300 * time.Millisecond)
		case <-t.Context().Done():
		}
		_, err := writer.ExecContext(context.Background(), "ROLLBACK")
		closeErr := writer.Close()
		if err == nil {
			err = closeErr
		}
		released <- err
	}()
	got := readSidebar(t, x).PullRequests[0]
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	if got.PR.Status != "merged" || got.Stale || got.MetadataUnavailable {
		t.Fatalf("expected confirmed merge after the writer released: %+v", got)
	}
	var status string
	if err := x.m.d.DB.ReadOnlySQL().QueryRowContext(t.Context(), `SELECT status FROM pr_status_cache WHERE url = ?`, x.f.pr.URL).Scan(&status); err != nil || status != "merged" {
		t.Fatalf("reported a merge without saving it: status=%q err=%v", status, err)
	}
	x.m = New(x.m.d)
	if got := readSidebar(t, x).PullRequests[0]; got.PR.Status != "merged" || x.f.reads != before+1 {
		t.Fatalf("restart did not use the committed observation: status=%q forge reads=%d", got.PR.Status, x.f.reads-before)
	}
}
