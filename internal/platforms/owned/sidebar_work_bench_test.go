package owned

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2"
	"github.com/ocman/ocman/internal/statev2/statev2test"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"golang.org/x/sys/unix"
)

type benchmarkObserver struct {
	*nativePlatform
	rows map[string]platforms.LiveState
}

func (p *benchmarkObserver) CachedSessionObservations() map[string]platforms.LiveState {
	return p.rows
}

type sidebarStatements struct{ overrides, writes atomic.Uint64 }

func (*sidebarStatements) OnStart(context.Context, sdktrace.ReadWriteSpan) {}
func (*sidebarStatements) Shutdown(context.Context) error                  { return nil }
func (*sidebarStatements) ForceFlush(context.Context) error                { return nil }
func (s *sidebarStatements) OnEnd(span sdktrace.ReadOnlySpan) {
	for _, attr := range span.Attributes() {
		if attr.Key != "db.query.summary" {
			continue
		}
		query := attr.Value.AsString()
		if strings.Contains(query, "from session_background_lifecycle") {
			s.overrides.Add(1)
		}
		if span.Name() == "sql.conn.exec" && (strings.HasPrefix(query, "update ") || strings.HasPrefix(query, "insert ") || strings.HasPrefix(query, "delete ")) {
			s.writes.Add(1)
		}
	}
}

func trackSidebarStatements(t testing.TB) *sidebarStatements {
	t.Helper()
	counts := &sidebarStatements{}
	previous := otel.GetTracerProvider()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(counts))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = provider.Shutdown(context.Background())
	})
	return counts
}

// Model one process with eight owner/source connections and 32 observed
// sessions each. The same fixture drives real SQLite reads and checkpoints.
func sidebarBenchWorkers(b *testing.B, connections, sessions int) []*sidebarWorker {
	b.Helper()
	ctx := b.Context()
	store, err := sessioncatalog.New(statetest.Open(b, sessioncatalog.Schema))
	if err != nil {
		b.Fatal(err)
	}
	history := statev2test.Open(b)
	var workers []*sidebarWorker
	for n := range connections {
		owner := fmt.Sprintf("owner-%d", n)
		p := &benchmarkObserver{nativePlatform: &nativePlatform{id: "test", source: "source"}, rows: map[string]platforms.LiveState{}}
		a, err := New(ctx, p, store, history, owner)
		if err != nil {
			b.Fatal(err)
		}
		instance := statev2.Instance{ID: owner, OwnerID: owner, Platform: "test", SourceKey: "source"}
		if err := history.RegisterInstance(ctx, instance); err != nil {
			b.Fatal(err)
		}
		for i := range sessions {
			id := fmt.Sprintf("session-%d", i)
			p.rows[id] = platforms.LiveState{Status: "idle"}
			p.nativePlatform.rows = append(p.nativePlatform.rows, db.Session{ID: id, Directory: "/repo"})
			row, err := a.canonical(ctx, id)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := history.Commit(ctx, statev2.Batch{Session: statev2.Session{Key: statev2.Key{InstanceID: owner, SessionID: row.ID}, Directory: "/repo", UpdatedAt: 30, ReadFormat: statev2.ConversationReadFormat}}); err != nil {
				b.Fatal(err)
			}
			if i%8 == 0 {
				if err := store.SetBackgroundLifecycle(ctx, row.ID, "shell", "service"); err != nil {
					b.Fatal(err)
				}
			}
			a.observeBackground(benchmarkBackgroundEvent(id, 1), "")
		}
		w := &sidebarWorker{adapter: a}
		if err := w.Start(ctx); err != nil {
			b.Fatal(err)
		}
		b.Cleanup(func() { _ = w.Close(context.Background()) })
		if err := w.snapshot(ctx); err != nil {
			b.Fatal(err)
		}
		workers = append(workers, w)
	}
	return workers
}

func benchmarkBackgroundEvent(id string, count int) []byte {
	return fmt.Appendf(nil, `{"type":"ocman.session.background","properties":{"sessionID":%q,"count":%d,"tasks":[{"id":"shell"}]}}`, id, count)
}

func sidebarCPU(b *testing.B) time.Duration {
	b.Helper()
	var usage unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &usage); err != nil {
		b.Fatal(err)
	}
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}

func BenchmarkSidebarWork(b *testing.B) {
	for _, workload := range []string{"idle", "burst"} {
		for _, mode := range []string{"work", "sql"} {
			b.Run(workload+"/"+mode, func(b *testing.B) {
				var statements *sidebarStatements
				if mode == "sql" {
					statements = trackSidebarStatements(b)
				}
				workers := sidebarBenchWorkers(b, 8, 32)
				var startedQueries, startedWrites uint64
				if statements != nil {
					startedQueries, startedWrites = statements.overrides.Load(), statements.writes.Load()
				}
				events := [2][4][]byte{}
				for count := range events {
					for i := range events[count] {
						events[count][i] = benchmarkBackgroundEvent(fmt.Sprintf("session-%d", i), count)
					}
				}
				b.ReportAllocs()
				cpu := sidebarCPU(b)
				for i := 0; b.Loop(); i++ {
					for _, w := range workers {
						if workload == "burst" && i%4 == 0 {
							for _, event := range events[(i/4)%2] {
								w.adapter.observeBackground(event, "")
							}
							if _, err := w.adapter.conversationObservations(b.Context()); err != nil {
								b.Fatal(err)
							}
						}
						// Simulate the due renewal every 20 half-second ticks.
						if i%20 == 19 {
							w.leaseUntil = time.Now().Add(time.Second)
						}
						if err := w.snapshot(b.Context()); err != nil {
							b.Fatal(err)
						}
					}
				}
				b.ReportMetric(float64(sidebarCPU(b)-cpu)/float64(b.N), "cpu-ns/op")
				if statements != nil {
					b.ReportMetric(float64(statements.overrides.Load()-startedQueries)/float64(b.N), "override-queries/op")
					b.ReportMetric(float64(statements.writes.Load()-startedWrites)/float64(b.N), "write-statements/op")
				}
			})
		}
	}
}

// Use the real worker cadence for lag, measured from event arrival through the
// publication callback and a successful compact read (not browser rendering).
// Run with -benchtime=20x for at least 160 samples across 20 tick phases.
func BenchmarkSidebarVisibility(b *testing.B) {
	workers := sidebarBenchWorkers(b, 8, 32)
	ctx, cancel := context.WithCancel(b.Context())
	defer cancel()
	type visibility struct {
		at    time.Time
		count int
	}
	updates := make([]chan visibility, len(workers))
	done := make(chan struct{}, len(workers))
	for i, w := range workers {
		updates[i] = make(chan visibility, 1)
		w.adapter.lifecycle.sink.OnSessionBackgroundChanged = func(_, id string) {
			row, err := w.adapter.SidebarSession(ctx, id)
			if err == nil && row != nil {
				select {
				case updates[i] <- visibility{time.Now(), row.BackgroundTaskCount}:
				case <-ctx.Done():
				}
			}
		}
		go func() { w.Run(ctx); done <- struct{}{} }()
	}
	defer func() {
		cancel()
		for range workers {
			<-done
		}
	}()
	// Sweep the phase rather than submitting each new event right after a tick.
	var lags []time.Duration
	for i := 0; b.Loop(); i++ {
		time.Sleep(time.Duration((i*137)%500) * time.Millisecond)
		count := i % 2
		started := time.Now()
		for _, w := range workers {
			w.adapter.observeBackground(benchmarkBackgroundEvent("session-0", count), "")
		}
		for _, ch := range updates {
			select {
			case seen := <-ch:
				if seen.count != count {
					b.Fatalf("published count %d, want %d", seen.count, count)
				}
				lags = append(lags, seen.at.Sub(started))
			case <-time.After(3 * time.Second):
				b.Fatal("sidebar change not visible")
			}
		}
	}
	slices.Sort(lags)
	b.ReportMetric(float64(lags[(95*len(lags)-1)/100].Microseconds())/1000, "p95-ms")
}
