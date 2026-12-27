package provider

import (
	"context"
	"sync"
)

// MCPGate holds the address of ocman's bound MCP listener, which is part of a
// supervisor's launch identity. The listener binds after the platforms are
// built, so launching or recovering before it is known would replace a healthy
// supervisor. The zero value does not wait.
type MCPGate struct {
	mu    sync.Mutex
	addr  string
	ready chan struct{} // non-nil until the first Publish
}

// NewMCPGate returns a gate whose Wait blocks until the first Publish.
func NewMCPGate() *MCPGate { return &MCPGate{ready: make(chan struct{})} }

// Publish records the listener's final address, empty when it is disabled or
// failed to bind, and releases the waiters. It reports whether the address
// replaced one that a supervisor may already have been launched with.
func (g *MCPGate) Publish(addr string) (rebound bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	changed := g.addr != addr
	g.addr = addr
	if g.ready != nil {
		close(g.ready)
		g.ready = nil
		return false
	}
	return changed
}

// Addr is the published address, empty without a listener.
func (g *MCPGate) Addr() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.addr
}

// Wait blocks until the address is published, the caller gives up or the
// platform closes.
func (g *MCPGate) Wait(ctx, platform context.Context) error {
	g.mu.Lock()
	ready := g.ready
	g.mu.Unlock()
	if ready == nil {
		return nil
	}
	select {
	case <-ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-platform.Done():
		return platform.Err()
	}
}
