package usagecollection

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/usagewire"
)

func TestUsageIdentityRotatesByMondayUTCOfReportDate(t *testing.T) {
	const legacyID = "3f70f326-5593-4b78-a31f-c67a23920334"
	path := filepath.Join(t.TempDir(), "state.db")
	legacy := Schema
	legacy.Tables = []string{"usage_collection"}
	legacy.Migrations = legacy.Migrations[:2]
	db, err := state.Open(path, legacy)
	if err != nil {
		t.Fatal(err)
	}
	// The old client acknowledged Sunday's activity before upgrading. Its model
	// summary is still eligible, but must not be sent with the legacy public ID.
	_, err = db.SQL().ExecContext(t.Context(), `INSERT INTO usage_collection(id,installation_id,daily_from,sent_date)
		VALUES(1,?,'2026-12-01','2026-12-27')`, legacyID)
	if closeErr := db.Close(); err != nil || closeErr != nil {
		t.Fatalf("seed pre-upgrade state: insert=%v, close=%v", err, closeErr)
	}
	db, err = state.Open(path, Schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	reports := make(chan usagewire.Report, 5)
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var report usagewire.Report
		if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
			t.Error(err)
		}
		reports <- report
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(relay.Close)
	deps := Deps{Store: db, RelayURL: func() string { return relay.URL }, Daily: func(context.Context, time.Time) (usagewire.Daily, error) {
		return usagewire.Daily{Sessions: 1, Models: []usagewire.ModelUsage{{Model: "gpt-5.4", Sessions: 1}}}, nil
	}}
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) // Monday
	m := NewModule(deps)
	m.now = func() time.Time { return now }
	m.sendDaily(t.Context()) // First send after upgrade: keep Sunday's summary under a weekly ID.
	if len(reports) != 1 {
		t.Fatalf("got %d reports after upgrade, want Sunday's summary", len(reports))
	}
	summary := <-reports
	if summary.Date != "2026-12-27" || summary.Daily == nil || !summary.Valid(now) || summary.InstallationID == legacyID {
		t.Fatalf("unexpected Sunday summary after upgrade: %+v", summary)
	}
	activity := func() {
		m.RecordActivity(t.Context())
		m.sendPending(t.Context())
	}
	activity()
	m = NewModule(deps) // Same state across a restart.
	m.now = func() time.Time { return now }
	now = time.Date(2027, 1, 4, 0, 45, 0, 0, time.FixedZone("UTC+1", 3600)) // Still Sunday UTC.
	activity()
	now = now.Add(15 * time.Minute) // Monday 00:00 UTC, after the send backoff.
	activity()
	m.sendDaily(t.Context()) // Sunday's summary must use Sunday's ID.
	now = now.AddDate(0, 0, 1)
	m.sendDaily(t.Context())

	wantDates := []string{"2026-12-28", "2027-01-03", "2027-01-04", "2027-01-03", "2027-01-04"}
	if len(reports) != len(wantDates) {
		t.Fatalf("got %d reports, want %d", len(reports), len(wantDates))
	}
	var ids []string
	for i, date := range wantDates {
		report := <-reports
		day, err := time.Parse(time.DateOnly, date)
		if err != nil {
			t.Fatal(err)
		}
		if report.Date != date || (report.Daily != nil) != (i >= 3) || !report.Valid(day.AddDate(0, 0, 1)) {
			t.Fatalf("unexpected report %d: %+v", i, report)
		}
		ids = append(ids, report.InstallationID)
	}
	if ids[0] != ids[1] || ids[1] != ids[3] || ids[2] != ids[4] || ids[1] == ids[2] {
		t.Errorf("usage IDs do not match the report weeks: %v", ids)
	}
	if ids[0] == legacyID || ids[2] == legacyID {
		t.Error("an upgraded client still sent its old persistent ID")
	}
	if summary.InstallationID == ids[0] {
		t.Error("pre-upgrade Sunday summary used the new Monday's ID")
	}
}

func TestStaleActivityDoesNotResetDailyEligibilityOnRestart(t *testing.T) {
	m, _ := fixture(t)
	now := m.now()
	m.now = func() time.Time { return now }
	m.deps.Daily = func(_ context.Context, day time.Time) (usagewire.Daily, error) {
		if got := day.Format(time.DateOnly); got != "2026-11-12" {
			t.Errorf("day = %s, want 2026-11-12", got)
		}
		return usagewire.Daily{Sessions: 1, Models: []usagewire.ModelUsage{{Model: "gpt-5.4", Sessions: 1}}}, nil
	}
	var ordinary, daily int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/usage":
			ordinary++
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/v1/usage/daily":
			daily++
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Error(r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	m.deps.RelayURL = func() string { return srv.URL }
	m.sendDaily(t.Context()) // Establish eligibility on Nov 11.
	now = now.AddDate(0, 0, 1)
	m.RecordActivity(t.Context())
	m.sendPending(t.Context()) // Nov 12 report fails and stays pending.
	now = now.AddDate(0, 0, 1)
	restart := NewModule(m.deps)
	restart.now = m.now
	restart.sendPending(t.Context()) // Discards the stale Nov 12 activity.
	restart.sendDaily(t.Context())
	if ordinary != 1 || daily != 1 {
		t.Fatalf("ordinary attempts = %d, daily reports = %d; want 1 of each", ordinary, daily)
	}
}

func TestDailyModelReportingLifecycle(t *testing.T) {
	m, _ := fixture(t)
	var reports []usagewire.Report
	status := http.StatusServiceUnavailable
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/usage/daily" {
			t.Error(r.URL.Path)
		}
		var report usagewire.Report
		if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
			t.Error(err)
		}
		reports = append(reports, report)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	m.deps.RelayURL = func() string { return srv.URL }
	now := m.now()
	m.now = func() time.Time { return now }
	calls := 0
	m.deps.Daily = func(_ context.Context, day time.Time) (usagewire.Daily, error) {
		calls++
		if day.Format(time.DateOnly) != "2026-11-12" || day.Hour() != 0 {
			t.Errorf("unexpected bucket %s", day)
		}
		return usagewire.Daily{Sessions: 1, Models: []usagewire.ModelUsage{{Model: "gpt-5.4", Sessions: 1, InputTokens: 4}}}, nil
	}
	m.sendDaily(t.Context()) // Nov 11: first observation of consent.
	now = now.AddDate(0, 0, 1)
	m.sendDaily(t.Context()) // Nov 12: no Nov 11 partial bucket.
	if len(reports) != 0 {
		t.Fatal("backfilled activity")
	}
	now = now.AddDate(0, 0, 1)
	m.sendDaily(t.Context())
	m.sendDaily(t.Context()) // Retry throttled.
	if len(reports) != 1 || reports[0].Daily == nil || !reports[0].Valid(now) {
		t.Fatal("missing or invalid closed-day report")
	}
	now = now.Add(15 * time.Minute)
	status = http.StatusNoContent
	m.sendDaily(t.Context())
	restart := NewModule(m.deps)
	restart.now = m.now
	restart.sendDaily(t.Context())
	if len(reports) != 2 || reports[0].InstallationID != reports[1].InstallationID {
		t.Fatal("retry or durable acknowledgement failed")
	}
	if w := setting(t, restart, "POST", `{"enabled":false}`); w.Code != 200 {
		t.Fatal(w.Code)
	}
	now = now.AddDate(0, 0, 1)
	restart.sendDaily(t.Context())
	if len(reports) != 2 || calls != 2 {
		t.Fatal("read or sent daily usage after opt out")
	}
}
