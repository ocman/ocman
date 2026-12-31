package acpbackend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

func (b *backend) serveHTTP(w http.ResponseWriter, r *http.Request) {
	// An idle edge releases the owner queue even if ingestion still lags.
	// Keep the spool in that window. The supervisor still owns sequence
	// validation, cursor leases and actual pruning.
	if r.Method == http.MethodPost {
		if rest, ok := strings.CutPrefix(r.URL.Path, "/sessions/"); ok {
			if id, ok := strings.CutSuffix(rest, "/ack"); ok && validID(id) {
				if s := b.get(id); s != nil {
					s.ack.Lock()
					defer s.ack.Unlock()
					// A turn the agent never recorded changes no native file, so
					// no receipt may ever release it. Let it expire here.
					if !b.canAck(s) {
						if err := b.releaseExpired(r.Context(), s); err != nil {
							providersupervisor.Replies{}.Reply(w, nil, err)
							return
						}
					}
					if !b.canAck(s) {
						// The headless watcher retries only on reconnect,
						// so complete the acknowledgment once s releases.
						var ack providerprotocol.TurnAck
						if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&ack) == nil && ack.Sequence > s.deferredAck {
							s.deferredAck = ack.Sequence
						}
						providersupervisor.Replies{}.Reply(w, nil, platforms.ErrBusy)
						return
					}
				}
			}
		}
	}
	b.sup.ServeHTTP(w, r)
}

func (b *backend) serveSocket(ctx context.Context, socket string) error {
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }() // Unix listeners remove their own path
	if err := os.Chmod(socket, 0600); err != nil {
		return err
	}
	server := &http.Server{Handler: http.HandlerFunc(b.serveHTTP), ReadHeaderTimeout: 5 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	if b.enter() {
		go func() {
			defer b.work.Done()
			b.sweepRetainedEvery(ctx, retainTimeout/4)
		}()
	}
	if b.enter() {
		go func() {
			defer b.work.Done()
			b.maintainEvery(ctx, retainTimeout/4)
		}()
	}
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (b *backend) maintainEvery(ctx context.Context, period time.Duration) {
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			b.maintain(ctx, now)
		}
	}
}

// maintain completes deferred acknowledgments of released sessions and stops
// idle agent children.
func (b *backend) maintain(ctx context.Context, now time.Time) {
	b.mu.Lock()
	sessions := slices.Collect(maps.Values(b.sessions))
	b.mu.Unlock()
	for _, s := range sessions {
		b.completeAck(ctx, s)
	}
	b.reapClients(now)
}

// completeAck forwards a refused acknowledgment to the supervisor once
// nothing retained holds s, under the same sequence and lease checks.
func (b *backend) completeAck(ctx context.Context, s *session) {
	s.ack.Lock()
	defer s.ack.Unlock()
	if s.deferredAck == 0 || !b.canAck(s) {
		return
	}
	body, err := json.Marshal(providerprotocol.TurnAck{Sequence: s.deferredAck})
	if err != nil {
		return
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/sessions/"+s.id+"/ack", bytes.NewReader(body))
	if err != nil {
		return
	}
	w := &statusWriter{header: http.Header{}, status: http.StatusOK}
	b.sup.ServeHTTP(w, r)
	// A rejection is final: the sequence was superseded or pruned.
	if w.status < http.StatusInternalServerError {
		s.deferredAck = 0
		return
	}
	slog.Warn("Completing deferred agent acknowledgment", "platform", b.opts.Agent.ID, "native_session_id", s.id, "status", w.status)
}

type statusWriter struct {
	header http.Header
	status int
}

func (w *statusWriter) Header() http.Header         { return w.header }
func (w *statusWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *statusWriter) WriteHeader(status int)      { w.status = status }
