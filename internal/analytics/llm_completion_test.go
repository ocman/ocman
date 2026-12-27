package analytics

import (
	"context"
	"fmt"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/statev2"
)

// llmTelemetryFixture runs scanner ticks over a real store and reports the
// output tokens and requests exported so far.
type llmTelemetryFixture struct {
	t     *testing.T
	store *statev2.DB
	// newest is the creation time of the newest message stored at the start.
	newest int64
	// source is the instance that put stores messages for.
	source string
	// expose makes another source visible to the scanner.
	expose func(id string)
	now    time.Time
	tick   func()
	total  func() (requests, output int64)
}

func newLLMTelemetryFixture(t *testing.T) *llmTelemetryFixture {
	t.Helper()
	f, h, now := analyticsParityFixture(t)
	reader := metric.NewManualReader()
	provider := metric.NewMeterProvider(metric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	metrics, err := newLLMMetrics(provider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	var cursor db.LLMMessageCursor
	seeded := false
	sum := func(rm metricdata.ResourceMetrics, name string) (total int64) {
		for _, scope := range rm.ScopeMetrics {
			for _, instrument := range scope.Metrics {
				if data, ok := instrument.Data.(metricdata.Sum[int64]); ok && instrument.Name == name {
					for _, point := range data.DataPoints {
						total += point.Value
					}
				}
			}
		}
		return total
	}
	fixture := &llmTelemetryFixture{t: t, store: h.Store, newest: now.UnixMilli(), source: "one", now: now,
		expose: func(id string) { h.Instances = func() ([]string, bool) { return []string{"one", id}, true } },
		tick:   func() { f.runStoredLLMMetricsTick(t.Context(), metrics, &cursor, &seeded) },
		total: func() (int64, int64) {
			var rm metricdata.ResourceMetrics
			if err := reader.Collect(context.Background(), &rm); err != nil {
				t.Fatal(err)
			}
			return sum(rm, "ocman.llm.requests"), sum(rm, "ocman.llm.tokens.output")
		}}
	f.now = func() time.Time { return fixture.now }
	return fixture
}

// put stores one assistant message; completed 0 means it is still running.
func (f *llmTelemetryFixture) put(id string, created, completed, output int64) {
	f.t.Helper()
	finish := ""
	if completed > 0 {
		finish = "stop"
	}
	f.putFinish(id, finish, created, completed, output)
}

func (f *llmTelemetryFixture) putFinish(id, finish string, created, completed, output int64) {
	f.t.Helper()
	key := statev2.Key{InstanceID: f.source, SessionID: f.source + "-root"}
	state, err := f.store.SessionState(f.t.Context(), key)
	if err != nil {
		f.t.Fatal(err)
	}
	data := fmt.Sprintf(`{"role":"assistant","providerID":"p","modelID":"m","finish":%q,"tokens":{"output":%d},"time":{"created":%d,"completed":%d}}`,
		finish, output, created, completed)
	if _, err := f.store.Commit(f.t.Context(), statev2.Batch{ExpectedRevision: state.Revision,
		Session: statev2.Session{Key: key, Title: "Root", Directory: "/repo", CreatedAt: created, UpdatedAt: created},
		Messages: []statev2.Message{{ID: id, Role: "assistant", Provider: "p", Model: "m", CreatedAt: created, CompletedAt: completed,
			TokensOutput: output, Finish: finish, Extensions: []byte(data)}}}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *llmTelemetryFixture) want(step string, requests, output int64) {
	f.t.Helper()
	if gotRequests, gotOutput := f.total(); gotRequests != requests || gotOutput != output {
		f.t.Errorf("%s: requests=%d output=%d, want %d and %d", step, gotRequests, gotOutput, requests, output)
	}
}

func TestLLMMetricsWaitForCompletion(t *testing.T) {
	f := newLLMTelemetryFixture(t)
	now := f.newest
	f.put("before", now+50, 0, 0)
	f.tick() // seeds

	f.put("long", now+100, 0, 0)
	f.tick()
	f.want("running", 0, 0)
	f.put("long", now+100, now+900, 5000)
	f.put("before", now+50, now+950, 70)
	f.tick()
	f.want("completed after a tick", 2, 5070)

	// A later write to a counted message does not count it again.
	f.put("long", now+100, now+900, 5000)
	f.tick()
	f.want("rewritten", 2, 5070)

	// Some turns end with a completion time but no finish reason.
	f.put("unnamed", now+200, 0, 0)
	f.tick()
	f.putFinish("unnamed", "", now+200, now+990, 30)
	f.tick()
	f.want("completed without a finish reason", 2, 5070)
	f.now = f.now.Add(11 * time.Minute)
	f.tick()
	f.want("no finish reason after the grace", 3, 5100)
}

func TestLLMMetricsCountMessagesStoredLate(t *testing.T) {
	f := newLLMTelemetryFixture(t)
	now := f.newest
	f.tick() // seeds

	f.put("newer", now+300, now+400, 100)
	f.tick()
	f.put("older", now+250, now+500, 9000)
	f.tick()
	f.want("stored after a newer message", 2, 9100)

	// History imported while running predates the scanner.
	f.put("history", now-9000, now-8000, 40)
	f.tick()
	f.want("imported history", 2, 9100)
}

// A Claude record carries the time of its last line, so an open reply already
// has a completion time. Only its final version may be counted.
func TestLLMMetricsWaitForTheFinalReply(t *testing.T) {
	f := newLLMTelemetryFixture(t)
	f.tick() // seeds

	f.putFinish("reply", "", f.newest+100, f.newest+200, 10)
	f.tick()
	f.want("open", 0, 0)
	f.put("reply", f.newest+100, f.newest+900, 5000)
	f.tick()
	f.want("final", 1, 5000)
}

func TestLLMMetricsSkipHistoryThatCompletesLate(t *testing.T) {
	f := newLLMTelemetryFixture(t)
	f.put("history", f.newest-500, 0, 0)
	f.put("live", f.newest-400, 0, 0)
	f.tick() // seeds

	f.put("history", f.newest-500, f.newest-100, 40)
	f.put("live", f.newest-400, f.newest+100, 5)
	f.tick()
	f.want("completed on each side of the start", 1, 5)
}

// Sources register one by one at startup, and their stored rows can precede
// those the scanner has already passed.
func TestLLMMetricsWatchSourcesThatRegisterLate(t *testing.T) {
	f := newLLMTelemetryFixture(t)
	if err := f.store.RegisterInstance(t.Context(), statev2.Instance{ID: "two", OwnerID: "owner", SourceKey: "two", Platform: "test"}); err != nil {
		t.Fatal(err)
	}
	f.source = "two"
	f.put("running", f.newest-50, 0, 0)
	f.put("history", f.newest-900, f.newest-800, 40)
	f.source = "one"
	f.put("newer", f.newest-10, f.newest-5, 1)
	f.tick() // seeds without the second source

	f.expose("two")
	f.tick()
	f.want("registered", 0, 0)
	f.source = "two"
	f.put("running", f.newest-50, f.newest+100, 700)
	f.tick()
	f.tick()
	f.want("completed", 1, 700)
}

// Whether a slow reply counts must not depend on when the scanner looked.
func TestLLMMetricsCountRepliesThatTakeDays(t *testing.T) {
	for _, polledMeanwhile := range []bool{false, true} {
		t.Run(fmt.Sprintf("polled=%v", polledMeanwhile), func(t *testing.T) {
			f := newLLMTelemetryFixture(t)
			f.tick() // seeds
			f.put("slow", f.newest+100, 0, 0)
			f.tick()

			f.now = f.now.Add(25 * time.Hour)
			if polledMeanwhile {
				f.tick()
			}
			f.put("slow", f.newest+100, f.now.UnixMilli(), 60)
			f.tick()
			f.want("completed after a day", 1, 60)

			// History that never finished is not watched.
			f.put("abandoned", f.newest-9000, 0, 0)
			f.tick()
			f.put("abandoned", f.newest-9000, f.now.UnixMilli(), 40)
			f.tick()
			f.want("abandoned", 1, 60)
		})
	}
}

// What another run may already have counted is history, whichever source it is
// in. Only the part of a late source stored or finished since is new.
func TestLLMMetricsSkipHistoryOfSourcesThatRegisterLate(t *testing.T) {
	f := newLLMTelemetryFixture(t)
	if err := f.store.RegisterInstance(t.Context(), statev2.Instance{ID: "two", OwnerID: "owner", SourceKey: "two", Platform: "test"}); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Hour)
	f.source = "two"
	f.put("history", f.newest+100, f.newest+200, 40) // newer than anything in the first source
	f.put("finishing", f.newest+300, 0, 0)
	f.tick() // seeds without the second source

	f.now = f.now.Add(time.Minute)
	f.put("finishing", f.newest+300, f.now.UnixMilli(), 7)
	f.put("stored since", f.newest+400, f.newest+500, 600)
	f.expose("two")
	f.tick()
	f.tick()
	f.want("registered", 2, 607)
}

// A source can take long to register. What finishes meanwhile still counts,
// however old the reply is by then.
func TestLLMMetricsCountRepliesFinishedBeforeTheirSourceRegisters(t *testing.T) {
	f := newLLMTelemetryFixture(t)
	if err := f.store.RegisterInstance(t.Context(), statev2.Instance{ID: "two", OwnerID: "owner", SourceKey: "two", Platform: "test"}); err != nil {
		t.Fatal(err)
	}
	f.source = "two"
	f.put("slow", f.newest-100, 0, 0)
	f.tick() // seeds without the second source

	f.now = f.now.Add(25 * time.Hour)
	f.put("slow", f.newest-100, f.now.UnixMilli(), 80)
	f.expose("two")
	f.tick()
	f.tick()
	f.want("registered", 1, 80)
}

// The first scan that sees a late source must not make its history count.
func TestLLMMetricsKeepTheCutoffForSourcesThatRegisterLate(t *testing.T) {
	f := newLLMTelemetryFixture(t)
	if err := f.store.RegisterInstance(t.Context(), statev2.Instance{ID: "two", OwnerID: "owner", SourceKey: "two", Platform: "test"}); err != nil {
		t.Fatal(err)
	}
	f.source = "two"
	f.put("over", f.newest+100, 0, 0)
	f.put("running", f.newest+200, 0, 0)
	f.put("newest", f.newest+500, f.newest+600, 1)
	f.now = f.now.Add(time.Hour)
	f.tick() // seeds without the second source
	f.expose("two")
	f.tick()

	f.put("over", f.newest+100, f.newest+400, 40)
	f.put("running", f.newest+200, f.now.UnixMilli()+1, 7)
	f.tick()
	f.want("final snapshots", 1, 7)
}
