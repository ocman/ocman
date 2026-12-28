package server

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/ocman/ocman/internal/httpx"
)

const (
	// The composer gives up on a send after about half a minute.
	sendReceiptTTL      = 5 * time.Minute
	maxIdempotencyIDLen = 128
)

// sendReceipts remembers what became of recent sends by the ID the browser gave
// them, so a repeat after a lost answer is not delivered a second time.
type sendReceipts struct {
	mu   sync.Mutex
	sent map[string]*sendReceipt
}

type sendReceipt struct {
	done   chan struct{}
	at     time.Time
	status int // zero while the send runs
	body   string
}

// claim returns finish for the caller that must deliver the send. For a repeat
// it waits for the first attempt and returns its answer; both are empty when
// ctx ends first.
func (s *sendReceipts) claim(ctx context.Context, key string, now time.Time) (finish func(status int, body string), prior sendReceipt) {
	for {
		s.mu.Lock()
		for k, r := range s.sent {
			if r.status != 0 && now.Sub(r.at) > sendReceiptTTL {
				delete(s.sent, k)
			}
		}
		running := s.sent[key]
		if running == nil {
			r := &sendReceipt{done: make(chan struct{}), at: now}
			if s.sent == nil {
				s.sent = map[string]*sendReceipt{}
			}
			s.sent[key] = r
			s.mu.Unlock()
			return func(status int, body string) { s.finish(key, r, status, body) }, sendReceipt{}
		}
		s.mu.Unlock()
		select {
		case <-running.done:
		case <-ctx.Done():
			return nil, sendReceipt{}
		}
		s.mu.Lock()
		prior = *running
		s.mu.Unlock()
		if prior.status != 0 {
			return nil, prior
		}
	}
}

// finish records the answer; a zero status forgets the send, which delivered
// nothing and may be tried again.
func (s *sendReceipts) finish(key string, r *sendReceipt, status int, body string) {
	s.mu.Lock()
	r.status, r.body = status, body
	if status == 0 {
		delete(s.sent, key)
	}
	s.mu.Unlock()
	close(r.done)
}

type sendOutcome struct {
	http.ResponseWriter
	status int
}

func (w *sendOutcome) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *sendOutcome) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// deliverOnce runs next once for requests that carry the same Idempotency-Key.
// It wraps the conversation lock: a repeat must wait for the running send's
// answer, not be refused because that send holds the lock.
func (s *Server) deliverOnce(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("Idempotency-Key")
		if id == "" || len(id) > maxIdempotencyIDLen {
			next(w, r)
			return
		}
		finish, prior := s.sendReceipts.claim(r.Context(), r.PathValue("id")+"\x00"+id, time.Now())
		switch {
		case finish != nil:
			out := &sendOutcome{ResponseWriter: w}
			defer func() {
				switch {
				case out.status == http.StatusNoContent:
					finish(out.status, "")
				case out.Header().Get(httpx.DeliveryHeader) != "":
					finish(out.status, httpx.UnconfirmedDelivery)
				default:
					finish(0, "")
				}
			}()
			next(out, r)
		case prior.status == http.StatusNoContent:
			w.WriteHeader(prior.status)
		case prior.status != 0:
			w.Header().Set(httpx.DeliveryHeader, "unconfirmed")
			http.Error(w, prior.body, prior.status)
		}
	}
}
