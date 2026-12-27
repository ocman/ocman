package providersupervisor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/providerprotocol"
)

// frameWriter is an attached stream that signals each delivered event frame.
type frameWriter struct {
	header http.Header
	ready  chan struct{}
	once   sync.Once
	frames chan struct{}
}

func (w *frameWriter) Header() http.Header { return w.header }
func (w *frameWriter) WriteHeader(int)     {}
func (w *frameWriter) Flush()              { w.once.Do(func() { close(w.ready) }) }
func (w *frameWriter) Write(b []byte) (int, error) {
	if w.frames != nil && len(b) > 3 && string(b[:3]) == "id:" {
		w.frames <- struct{}{}
	}
	return len(b), nil
}

// BenchmarkAttachedStreams measures publishing one delta of a long,
// unacknowledged turn until every stream that carries it has delivered it.
// Every session has an earlier acknowledged turn, as in a running supervisor.
func BenchmarkAttachedStreams(b *testing.B) {
	const sessions = 8
	for _, turn := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprint("turn=", turn), func(b *testing.B) {
			s := supervisor(b)
			delta := func(id string) providerprotocol.Event {
				return event("message.part.delta", fmt.Sprintf(`{"sessionID":%q,"messageID":"m","partID":"p","field":"text","delta":"a few words "}`, id))
			}
			for i := range sessions {
				id := fmt.Sprint("s", i)
				if err := s.Publish(event("session.idle", fmt.Sprintf(`{"sessionID":%q}`, id)), nil); err != nil {
					b.Fatal(err)
				}
				if w := request(s, "POST", "/sessions/"+id+"/ack", fmt.Sprintf(`{"sequence":%d}`, s.seq)); w.Code != http.StatusNoContent {
					b.Fatal(w.Code)
				}
				for range turn {
					if err := s.Publish(delta(id), nil); err != nil {
						b.Fatal(err)
					}
				}
			}

			ctx, cancel := context.WithCancel(b.Context())
			var streams sync.WaitGroup
			defer streams.Wait()
			defer cancel()
			after := s.seq
			attach := func(query string, delivers bool) *frameWriter {
				w := &frameWriter{header: http.Header{}, ready: make(chan struct{})}
				if delivers {
					w.frames = make(chan struct{}, 1)
				}
				r := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/events?after=%d%s", after, query), nil).WithContext(ctx)
				streams.Go(func() { s.ServeHTTP(w, r) })
				<-w.ready
				return w
			}
			scoped := func(id string) string {
				s.mu.Lock()
				defer s.mu.Unlock()
				lease, err := s.newScopedLease(after, time.Now().Add(time.Hour), id)
				if err != nil {
					b.Fatal(err)
				}
				return "&lease=" + lease
			}
			delivering := []*frameWriter{
				attach("&consumer=headless", true),
				attach("", true),
				attach(scoped("s0"), true),
				attach(scoped("s0"), true),
			}
			attach(scoped("s1"), false)
			attach(scoped("s2"), false)

			next := delta("s0")
			b.ReportAllocs()
			for b.Loop() {
				if err := s.Publish(next, nil); err != nil {
					b.Fatal(err)
				}
				for _, w := range delivering {
					<-w.frames
				}
				// Keep the turn's length independent of b.N.
				s.mu.Lock()
				p := s.sessions["s0"]
				p.records = p.records[:turn]
				s.mu.Unlock()
			}
		})
	}
}
