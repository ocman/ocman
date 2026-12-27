package providersupervisor

import (
	"testing"
	"time"
)

// Publish is on the path of every streamed event of every provider session.
// Records are cleared periodically, as acknowledged turns are, so the
// benchmark measures publishing and not a growing heap.
func BenchmarkPublish(b *testing.B) {
	s := supervisor(b)
	delta := event("message.part.delta", `{"sessionID":"s","messageID":"m","partID":"p","field":"text","delta":"a few words "}`)
	latencies := make([]time.Duration, 0, b.N)
	for b.Loop() {
		start := time.Now()
		if err := s.Publish(delta, nil); err != nil {
			b.Fatal(err)
		}
		latencies = append(latencies, time.Since(start))
		if len(latencies)%2048 == 0 {
			s.mu.Lock()
			s.sessions["s"].records = nil
			s.mu.Unlock()
		}
	}
	var worst time.Duration
	for _, latency := range latencies {
		worst = max(worst, latency)
	}
	b.ReportMetric(float64(worst.Nanoseconds()), "max-ns/op")
}
