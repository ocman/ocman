package analytics

import (
	"context"
	"fmt"
	"testing"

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
	return &llmTelemetryFixture{t: t, store: h.Store, newest: now.UnixMilli(),
		tick: func() { f.runStoredLLMMetricsTick(t.Context(), metrics, &cursor, &seeded) },
		total: func() (int64, int64) {
			var rm metricdata.ResourceMetrics
			if err := reader.Collect(context.Background(), &rm); err != nil {
				t.Fatal(err)
			}
			return sum(rm, "ocman.llm.requests"), sum(rm, "ocman.llm.tokens.output")
		}}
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
	key := statev2.Key{InstanceID: "one", SessionID: "root"}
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
	f.want("completed without a finish reason", 3, 5100)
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
