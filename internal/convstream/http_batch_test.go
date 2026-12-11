package convstream

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/convevents"
)

type recordingSSEWriter struct {
	*httptest.ResponseRecorder
	writes          []string
	attempts        []string
	flushes         int
	failAt          int
	failOnceContain string
	failedOnce      bool
	onFlush         func(writes []string)
}

func (r *recordingSSEWriter) Write(p []byte) (int, error) {
	s := string(p)
	r.attempts = append(r.attempts, s)
	if r.failOnceContain != "" && !r.failedOnce && strings.Contains(s, r.failOnceContain) {
		r.failedOnce = true
		return 0, errors.New("write failed")
	}
	if r.failAt > 0 && len(r.writes)+1 >= r.failAt {
		return 0, errors.New("write failed")
	}
	r.writes = append(r.writes, s)
	return r.ResponseRecorder.Write(p)
}

func (r *recordingSSEWriter) Flush() {
	r.flushes++
	r.ResponseRecorder.Flush()
	if r.onFlush != nil {
		r.onFlush(r.writes)
	}
}

func TestSSEOutPumpBatchesReplayAndLiveBurstDeterministically(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	watchdog := time.AfterFunc(2*time.Second, cancel)
	defer watchdog.Stop()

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

	rec := &recordingSSEWriter{
		ResponseRecorder: httptest.NewRecorder(),
		onFlush: func(writes []string) {
			if strings.Contains(writes[len(writes)-1], "live3") {
				cancel()
			}
		},
	}
	out := &sseOut{w: rec, rc: http.NewResponseController(rec)}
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

func TestSSEOutPumpSplitsLiveBurstAtByteLimit(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	watchdog := time.AfterFunc(2*time.Second, cancel)
	defer watchdog.Stop()

	big1 := []byte("event: oce\ndata: B1-" + strings.Repeat("a", 40<<10) + "\n\n")
	big2 := []byte("event: oce\ndata: B2-" + strings.Repeat("b", 40<<10) + "\n\n")
	big3 := []byte("event: oce\ndata: B3-" + strings.Repeat("c", 10<<10) + "\n\n")
	sub := &Subscription{
		Hello: frameMsg{seq: 1, frame: []byte("event: oce\ndata: hello\n\n")},
		ch:    make(chan frameMsg, 4),
		done:  make(chan struct{}),
	}
	sub.ch <- frameMsg{seq: 2, frame: big1}
	sub.ch <- frameMsg{seq: 3, frame: big2}
	sub.ch <- frameMsg{seq: 4, frame: big3}

	rec := &recordingSSEWriter{
		ResponseRecorder: httptest.NewRecorder(),
		onFlush: func(writes []string) {
			if strings.Contains(writes[len(writes)-1], "B3-") {
				cancel()
			}
		},
	}
	out := &sseOut{w: rec, rc: http.NewResponseController(rec)}
	out.pump(ctx, sub, make(chan time.Time))

	// Write 1: hello; Write 2: B1+B2 (~80 KiB hits >= 64 KiB cap and stops drain); Write 3: B3.
	if len(rec.writes) != 3 || rec.flushes != 3 {
		t.Fatalf("writes=%d flushes=%d, want 3", len(rec.writes), rec.flushes)
	}
	if !strings.Contains(rec.writes[1], "B1-") || !strings.Contains(rec.writes[1], "B2-") || strings.Contains(rec.writes[1], "B3-") {
		t.Fatalf("expected B1+B2 in write 2 and B3 deferred to write 3")
	}
	if !strings.Contains(rec.writes[2], "B3-") {
		t.Fatalf("expected B3 in write 3")
	}
}

func TestSSEOutPumpSplitsRestartDrainAtByteLimitAndHandlesFailure(t *testing.T) {
	big1 := []byte("event: oce\ndata: R1-" + strings.Repeat("x", 40<<10) + "\n\n")
	big2 := []byte("event: oce\ndata: R2-" + strings.Repeat("y", 40<<10) + "\n\n")

	makeSub := func() *Subscription {
		done := make(chan struct{})
		close(done)
		sub := &Subscription{
			Epoch:  "ep1",
			Hello:  frameMsg{seq: 1, frame: []byte("event: oce\ndata: hello\n\n")},
			ch:     make(chan frameMsg, 2),
			done:   done,
			reason: convevents.ResetSourceRestarted,
			s:      &session{hub: NewHub(Options{})},
		}
		sub.ch <- frameMsg{seq: 2, frame: big1}
		sub.ch <- frameMsg{seq: 3, frame: big2}
		return sub
	}

	runFinish := func(rec *recordingSSEWriter) (string, bool) {
		out := &sseOut{w: rec, rc: http.NewResponseController(rec)}
		sub := makeSub()
		var batch bytes.Buffer
		flush := func() bool {
			if batch.Len() == 0 {
				return true
			}
			ok := out.write(batch.Bytes())
			batch.Reset()
			return ok
		}
		return out.finishStopped(sub, &batch, sub.Hello.seq, flush)
	}

	// Success path: R1 (40 KiB) flushes in write 1, R2 (40 KiB) + stream.reset in write 2.
	rec := &recordingSSEWriter{ResponseRecorder: httptest.NewRecorder()}
	reason, ok := runFinish(rec)
	if !ok || reason != convevents.ResetSourceRestarted {
		t.Fatalf("finishStopped = (%q, %v), want (%q, true)", reason, ok, convevents.ResetSourceRestarted)
	}
	if len(rec.writes) != 2 || rec.flushes != 2 {
		t.Fatalf("writes=%d flushes=%d, want 2", len(rec.writes), rec.flushes)
	}
	if !strings.Contains(rec.writes[0], "R1-") || strings.Contains(rec.writes[0], "R2-") {
		t.Fatalf("expected only R1 in write 1")
	}
	if !strings.Contains(rec.writes[1], "R2-") || !strings.Contains(rec.writes[1], convevents.ResetSourceRestarted) {
		t.Fatalf("expected R2 + stream.reset in write 2")
	}

	// One-shot write failure on the intermediate R1 batch stops cleanly and
	// never attempts a subsequent StreamReset write.
	failRec := &recordingSSEWriter{ResponseRecorder: httptest.NewRecorder(), failOnceContain: "R1-"}
	reason, ok = runFinish(failRec)
	if ok || reason != "" {
		t.Fatalf("expected failure return on intermediate restart write error, got (%q, %v)", reason, ok)
	}
	if !failRec.failedOnce || len(failRec.attempts) != 1 {
		t.Fatalf("expected exactly 1 failed write attempt on R1, got failedOnce=%v attempts=%d", failRec.failedOnce, len(failRec.attempts))
	}
	if strings.Contains(strings.Join(failRec.attempts, ""), convevents.ResetSourceRestarted) {
		t.Fatalf("StreamReset must not be attempted after intermediate drain failure")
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
