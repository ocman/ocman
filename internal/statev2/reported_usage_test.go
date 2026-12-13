package statev2

import (
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/sessionusage"
)

func TestReportedUsageSurvivesReopenAndReplay(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "history.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	register(t, d, "first")
	register(t, d, "second")
	for _, u := range []sessionusage.ReportedUsage{
		{Used: 200, Size: 1000, ObservedAt: 1, Cost: &sessionusage.ReportedCost{Amount: 2, Currency: "USD"}},
		{Used: 100, Size: 1000, ObservedAt: 3, Cost: &sessionusage.ReportedCost{Amount: 0, Currency: "credits"}},
		{Used: 20, Size: 2000, ObservedAt: 4},
		{Used: 300, Size: 1000, ObservedAt: 2, Cost: &sessionusage.ReportedCost{Amount: 3, Currency: "USD"}},
	} {
		if err := d.RecordReportedUsage(ctx, "first", "thread", u); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.RecordReportedUsage(ctx, "second", "thread", sessionusage.ReportedUsage{Used: 0, Size: 123, ObservedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if got, err := reopened.ReportedUsage(ctx, "first", "thread"); err != nil || got == nil || got.Used != 20 || got.Size != 2000 || got.Cost == nil || *got.Cost != (sessionusage.ReportedCost{Currency: "credits"}) {
		t.Fatalf("reported usage = %+v, %v", got, err)
	}
	if got, err := reopened.ReportedUsage(ctx, "second", "thread"); err != nil || got == nil || got.Size != 123 || got.Cost != nil {
		t.Fatalf("second source usage = %+v, %v", got, err)
	}
}
