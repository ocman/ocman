package backend

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/platforms"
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
					// A turn agy never recorded changes no native file, so
					// no receipt may ever release it. Let it expire here.
					if !b.canAck(s) {
						if err := b.releaseExpired(r.Context(), s); err != nil {
							providersupervisor.Replies{}.Reply(w, nil, err)
							return
						}
					}
					if !b.canAck(s) {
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
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
