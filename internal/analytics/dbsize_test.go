package analytics

import (
	"context"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/statev2"
)

type storagePlatform struct {
	platforms.Platform
	items []platforms.StorageSize
	id    platforms.ID
	err   error
}

func (p storagePlatform) ID() platforms.ID {
	if p.id != "" {
		return p.id
	}
	return "opencode"
}
func (p storagePlatform) StorageSizes(context.Context) ([]platforms.StorageSize, error) {
	return p.items, p.err
}

func TestPlatformSizeFailureKeepsOtherSamplesAndSkipsRemotes(t *testing.T) {
	srv := newFixture(t)
	srv.deps.Platforms = func() []platforms.Platform {
		return []platforms.Platform{
			storagePlatform{err: context.DeadlineExceeded, items: []platforms.StorageSize{{Name: "opencode", SizeBytes: 100}}},
			storagePlatform{id: "claudecode", items: []platforms.StorageSize{{Name: "claudecode:raw", SizeBytes: 200}}},
			storagePlatform{id: "r-box:opencode", items: []platforms.StorageSize{{Name: "remote", SizeBytes: 300}}},
		}
	}
	if err := srv.collectDatabaseSizes(t.Context(), time.Now()); err == nil {
		t.Fatal("platform error not reported")
	}
	samples, err := srv.deps.Store.DatabaseSizeSamples(t.Context(), 0)
	if err != nil || len(samples) != 4 {
		t.Fatalf("samples = %+v, %v", samples, err)
	}
	for _, sample := range samples {
		if sample.Database == "remote" {
			t.Fatal("remote storage included in local chart")
		}
	}
}

func TestHistorySizeFailureDoesNotSuppressOtherDatabaseSamples(t *testing.T) {
	srv := newFixture(t)
	store, err := statev2.Open(t.TempDir() + "/history.db")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	srv.deps.HistoryAnalytics = func() *HistoryAnalytics { return &HistoryAnalytics{Store: store} }
	if err := srv.collectDatabaseSizes(t.Context(), time.Now()); err == nil {
		t.Fatal("closed history size did not report error")
	}
	samples, err := srv.deps.Store.DatabaseSizeSamples(t.Context(), 0)
	if err != nil || len(samples) != 1 {
		t.Fatalf("other samples lost: %+v, %v", samples, err)
	}
}

func TestDatabaseSizeCollectionWithoutStateDB(t *testing.T) {
	srv := newTestModule(Deps{})
	if err := srv.collectDatabaseSizes(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	srv.runDatabaseSizeLoop(context.Background())
}
