package remote

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
)

func startIncompatibleRemote(t *testing.T, maxDelay time.Duration, onHello func()) (*identityProtocolPeer, *Manager, int64) {
	t.Helper()
	prevBase, prevMax := reconnectBaseDelay, reconnectMaxDelay
	reconnectBaseDelay, reconnectMaxDelay = time.Millisecond, maxDelay
	t.Cleanup(func() { reconnectBaseDelay, reconnectMaxDelay = prevBase, prevMax })

	peer, conn := startHookedProtocolPeer(t, ProtocolVersion-1, onHello)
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
	peer, mgr, _ := startIncompatibleRemote(t, 20*time.Millisecond, nil)
	peer.version.Store(ProtocolVersion)
	testutil.WaitFor(t, waitTimeout, "the upgraded remote to register", func() bool {
		_, ok := mgr.registry.Get(platforms.ID(platforms.CompoundPlatformID("owner", "opencode")))
		return ok
	})
}

// Waiting for an upgrade must not climb through the short reconnect delays.
func TestManagerRetriesIncompatibleRemoteAtTheMaximumDelay(t *testing.T) {
	peer, mgr, id := startIncompatibleRemote(t, time.Hour, nil)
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
	handshake, resume := make(chan struct{}), make(chan struct{})
	_, conn := startHookedProtocolPeer(t, ProtocolVersion-1, func() {
		handshake <- struct{}{}
		<-resume
	})
	for _, want := range []Health{HealthConnecting, HealthIncompatible} {
		result := make(chan error, 1)
		go func() { result <- conn.Connect(t.Context()) }()
		<-handshake
		got := conn.Health()
		resume <- struct{}{}
		if err := <-result; err == nil || conn.Health() != HealthIncompatible {
			t.Fatalf("mismatch not reported: %v, health %s", err, conn.Health())
		}
		if got != want {
			t.Fatalf("health during handshake = %s, want %s", got, want)
		}
	}
}

// Editing a remote replaces its dial. A retry still in flight to the old
// address must not write its mismatch over the new address's saved state.
func TestReplacedRetryDoesNotOverwriteSavedHealth(t *testing.T) {
	var hellos atomic.Int32
	parked, resume := make(chan struct{}), make(chan struct{})
	_, mgr, id := startIncompatibleRemote(t, time.Millisecond, func() {
		if hellos.Add(1) == 2 {
			close(parked)
			<-resume
		}
	})
	<-parked
	reg := platforms.NewRegistry()
	reg.Register(&fakePlatform{id: "opencode"})
	token := "tok"
	if err := mgr.Update(t.Context(), id, "Box", startRealRemote(t, token, "replacement", reg), true, &token); err != nil {
		t.Fatal(err)
	}
	saved := func() state.Remote {
		row, err := mgr.store.GetRemote(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	testutil.WaitFor(t, waitTimeout, "the new address to be saved as connected", func() bool {
		return saved().LastHealth == string(HealthConnected)
	})
	close(resume)
	mgr.Stop() // joins the replaced dial
	if row := saved(); row.LastHealth != string(HealthConnected) || row.RemoteID != "replacement" {
		t.Fatalf("saved health = %s for %q, want the replacement's", row.LastHealth, row.RemoteID)
	}
}
