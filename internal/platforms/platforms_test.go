package platforms_test

import (
	"context"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
)

type fakePlatform = platformtest.Fake

// TestRegistry_PlatformForSession_OwnsFanout verifies that on a cold
// reverse-lookup cache (no RememberSessions call) the registry falls
// back to Platform.Owns rather than Platform.Session. This is the
// fast cold-path that avoids the heavy HTTP round-trip OpenCode's
// Session method makes.
func TestRegistry_PlatformForSession_OwnsFanout(t *testing.T) {
	reg := platforms.NewRegistry()
	a := &fakePlatform{
		PlatformID:  "a",
		SessionList: []db.Session{{ID: "owned-by-a"}},
	}
	b := &fakePlatform{
		PlatformID:  "b",
		SessionList: []db.Session{{ID: "owned-by-b"}},
	}
	reg.Register(a)
	reg.Register(b)

	got, ok := reg.PlatformForSession(context.Background(), "owned-by-b")
	if !ok {
		t.Fatalf("PlatformForSession(\"owned-by-b\") returned ok=false")
	}
	if got.ID() != "b" {
		t.Errorf("expected b, got %q", got.ID())
	}

	// Second call should hit the cache and still resolve correctly.
	got2, ok := reg.PlatformForSession(context.Background(), "owned-by-b")
	if !ok || got2.ID() != "b" {
		t.Errorf("cached lookup failed: ok=%v id=%q", ok, got2.ID())
	}
}
