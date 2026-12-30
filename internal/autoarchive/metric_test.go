package autoarchive

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state/statetest"
)

type namedPlatform struct{ *archivePlatform }

func (namedPlatform) NativeKind() platforms.ID { return "codex" }

// A collector has no database to look up a connection ID in.
func TestArchiveMetricNamesThePlatformType(t *testing.T) {
	counter := archivedSessions
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { archivedSessions = counter })
	var err error
	if archivedSessions, err = provider.Meter("test").Int64Counter("archived"); err != nil {
		t.Fatal(err)
	}
	store := statetest.Open(t)
	p := namedPlatform{&archivePlatform{id: "cnx_work", inactive: func(context.Context) ([]db.SessionArchiveCandidate, error) {
		return []db.SessionArchiveCandidate{{ID: "old", TimeUpdated: daysAgo(30)}}, nil
	}}}
	newModule(store, nil, p).ArchiveSessions(t.Context())

	var got metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.ScopeMetrics) != 1 {
		t.Fatalf("metrics = %+v", got)
	}
	want := attribute.NewSet(attribute.String("platform", "cnx_work"), attribute.String("platform_type", "codex"))
	points := got.ScopeMetrics[0].Metrics[0].Data.(metricdata.Sum[int64]).DataPoints
	if len(points) != 1 || points[0].Attributes != want {
		t.Fatalf("points = %+v", points)
	}
}
