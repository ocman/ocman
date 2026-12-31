package acpexecution

import (
	"context"
	"sync"
)

// sessionGate admits one holder per session.
type sessionGate struct {
	mu   sync.Mutex
	held map[string]chan struct{} // closed on release
}

func (g *sessionGate) acquire(ctx context.Context, id string) (release func(), err error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		g.mu.Lock()
		busy, ok := g.held[id]
		if !ok {
			done := make(chan struct{})
			if g.held == nil {
				g.held = map[string]chan struct{}{}
			}
			g.held[id] = done
			g.mu.Unlock()
			return func() {
				g.mu.Lock()
				delete(g.held, id)
				g.mu.Unlock()
				close(done)
			}, nil
		}
		g.mu.Unlock()
		select {
		case <-busy:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
