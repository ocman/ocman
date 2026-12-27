package remote

import (
	"testing"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
)

func startIncompatibleRemote(t *testing.T, maxDelay time.Duration) (*identityProtocolPeer, *Manager, int64) {
	t.Helper()
	prevBase, prevMax := reconnectBaseDelay, reconnectMaxDelay
	reconnectBaseDelay, reconnectMaxDelay = time.Millisecond, maxDelay
	t.Cleanup(func() { reconnectBaseDelay, reconnectMaxDelay = prevBase, prevMax })

	peer, conn := startIdentityProtocolPeer(t, ProtocolVersion-1)
	store := statetest.Open(t)
	mgr := NewManager(platforms.NewRegistry(), hostsvc.NewRouter(localStubHost{}), store, "opencode")
	t.Cleanup(mgr.Stop)
	id, err := mgr.Add(t.Context(), conn.address, "tok", "Box")
	if err != nil {
		t.Fatal(err)
	}
	// The persisted row is written once the attempt has failed.
	testutil.WaitFor(t, waitTimeout, "the mismatch to be recorded", func() bool {
		row, err := store.GetRemote(t.Context(), id)
		return err == nil && row.LastHealth == string(HealthIncompatible)
	})
	return peer, mgr, id
}

// A hub upgraded before its remote must pick the remote up once that is
// upgraded too, without anyone clicking Reconnect.
func TestManagerPicksUpRemoteThatBecomesCompatible(t *testing.T) {
	peer, mgr, _ := startIncompatibleRemote(t, 20*time.Millisecond)
	peer.version.Store(ProtocolVersion)
	testutil.WaitFor(t, waitTimeout, "the upgraded remote to register", func() bool {
		_, ok := mgr.registry.Get(platforms.ID(platforms.CompoundPlatformID("owner", "opencode")))
		return ok
	})
}

// Waiting for an upgrade must not climb through the short reconnect delays.
func TestManagerRetriesIncompatibleRemoteAtTheMaximumDelay(t *testing.T) {
	peer, mgr, id := startIncompatibleRemote(t, time.Hour)
	time.Sleep(50 * reconnectBaseDelay)
	if n := peer.hellos.Load(); n != 1 {
		t.Fatalf("handshakes = %d, want one until the maximum delay passed", n)
	}
	if conn, ok := mgr.Conn(id); !ok || conn.Health() != HealthIncompatible {
		t.Fatal("version mismatch is no longer visible")
	}
}

// Each retry would otherwise replace the reason with "connecting".
func TestRedialKeepsVersionMismatchVisible(t *testing.T) {
	peer, conn := startIdentityProtocolPeer(t, ProtocolVersion-1)
	var during Health
	peer.onHello = func() { during = conn.Health() }
	for _, want := range []Health{HealthConnecting, HealthIncompatible} {
		if err := conn.Connect(t.Context()); err == nil {
			t.Fatal("incompatible remote connected")
		}
		if during != want {
			t.Fatalf("health during handshake = %s, want %s", during, want)
		}
	}
}
