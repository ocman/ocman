package provider

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMCPGateReleasesWaitersOnFirstPublish(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:42", ""} { // empty: disabled or failed listener
		g := NewMCPGate()
		waited := make(chan error, 1)
		go func() { waited <- g.Wait(t.Context(), t.Context()) }()
		select {
		case err := <-waited:
			t.Fatalf("wait returned before publication: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
		if g.Publish(addr) {
			t.Fatal("first publication reported a rebind")
		}
		if err := <-waited; err != nil || g.Addr() != addr {
			t.Fatalf("after publishing %q: %q %v", addr, g.Addr(), err)
		}
		if g.Publish(addr) || !g.Publish("127.0.0.1:43") {
			t.Fatal("only a changed address is a rebind")
		}
	}
}

func TestMCPGateWaitStops(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	g := NewMCPGate()
	if err := g.Wait(canceled, t.Context()); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller: %v", err)
	}
	if err := g.Wait(t.Context(), canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("closed platform: %v", err)
	}
	if err := new(MCPGate).Wait(canceled, canceled); err != nil {
		t.Fatalf("ungated wait: %v", err)
	}
}
