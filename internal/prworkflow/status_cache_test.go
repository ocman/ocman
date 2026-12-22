package prworkflow

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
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
	x.f.err = errors.New("forge unavailable")
	x.m = New(x.m.d)
	if got := readSidebar(t, x).PullRequests[0]; got.PR.Status != "merged" || got.Stale || got.MetadataUnavailable {
		t.Fatalf("restart lost confirmed merge: %+v", got)
	}
	for _, query := range []string{"?refresh=true", "?sidebar=1&refresh=true", "?sidebar=1&revalidate=true"} {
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
