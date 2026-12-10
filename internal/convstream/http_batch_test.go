package convstream

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type recordingSSEWriter struct {
	*httptest.ResponseRecorder
	writes  []string
	flushes int
	failAt  int
}

func (r *recordingSSEWriter) Write(p []byte) (int, error) {
	if r.failAt > 0 && len(r.writes)+1 >= r.failAt {
		return 0, errors.New("write failed")
	}
	r.writes = append(r.writes, string(p))
	return r.ResponseRecorder.Write(p)
}

func (r *recordingSSEWriter) Flush() {
	r.flushes++
	r.ResponseRecorder.Flush()
}

func TestSSEOutPumpBatchesReplayAndBoundsChunkSize(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// Build replay frames that exceed maxSSEBatchBytes so replay splits into
	// multiple bounded writes instead of one giant write.
	bigFrame := []byte("event: oce\ndata: " + strings.Repeat("x", 40<<10) + "\n\n")
	sub := &Subscription{
		Hello:  frameMsg{seq: 1, frame: []byte("event: oce\ndata: hello\n\n")},
		Replay: []frameMsg{{seq: 2, frame: bigFrame}, {seq: 3, frame: bigFrame}},
		ch:     make(chan frameMsg, 8),
		done:   make(chan struct{}),
	}
	// Queue 3 live frames before pump starts so they drain in one batch.
	sub.ch <- frameMsg{seq: 4, frame: []byte("event: oce\ndata: live1\n\n")}
	sub.ch <- frameMsg{seq: 5, frame: []byte("event: oce\ndata: live2\n\n")}
	sub.ch <- frameMsg{seq: 6, frame: []byte("event: oce\ndata: live3\n\n")}

	rec := &recordingSSEWriter{ResponseRecorder: httptest.NewRecorder()}
	out := &sseOut{w: rec, rc: http.NewResponseController(rec)}
	go func() {
		// Wait briefly for replay + live burst to flush, then stop pump.
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()
	out.pump(ctx, sub, make(chan time.Time))

	// Replay: hello+bigFrame (~40 KiB) in write 1, second bigFrame (~40 KiB) in write 2,
	// live1+live2+live3 coalesced into write 3.
	if len(rec.writes) != 3 || rec.flushes != 3 {
		t.Fatalf("writes=%d flushes=%d, want 3 bounded flushes", len(rec.writes), rec.flushes)
	}
	joined := strings.Join(rec.writes, "")
	for _, want := range []string{"hello", "live1", "live2", "live3"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in stream output", want)
		}
	}
	if !strings.Contains(rec.writes[2], "live1") || !strings.Contains(rec.writes[2], "live3") {
		t.Fatalf("expected live burst in single batch write, got %q", rec.writes[2])
	}
}

func TestSSEOutPumpStopsOnWriteFailure(t *testing.T) {
	sub := &Subscription{
		Hello: frameMsg{seq: 1, frame: []byte("event: oce\ndata: hello\n\n")},
		ch:    make(chan frameMsg, 1),
		done:  make(chan struct{}),
	}
	rec := &recordingSSEWriter{ResponseRecorder: httptest.NewRecorder(), failAt: 1}
	out := &sseOut{w: rec, rc: http.NewResponseController(rec)}
	reason, ok := out.pump(t.Context(), sub, make(chan time.Time))
	if ok || reason != "" {
		t.Fatalf("expected failure return, got (%q, %v)", reason, ok)
	}
}
