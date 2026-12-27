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

// parkedHandshakes stops each handshake it is asked to at the peer until the
// test resumes it. Waits end with the test, so a failure cannot hang it.
type parkedHandshakes struct {
	reached, resume chan struct{}
}

func newParkedHandshakes() parkedHandshakes {
	return parkedHandshakes{make(chan struct{}), make(chan struct{})}
}

func (p parkedHandshakes) park(t *testing.T) {
	select {
	case p.reached <- struct{}{}:
	case <-t.Context().Done():
		return
	}
	select {
	case <-p.resume:
	case <-t.Context().Done():
	}
}

func (p parkedHandshakes) wait(t *testing.T) {
	t.Helper()
	select {
	case <-p.reached:
	case <-time.After(waitTimeout):
		t.Fatal("handshake never reached the peer")
	}
}

// Each retry would otherwise replace the reason with "connecting".
func TestRedialKeepsVersionMismatchVisible(t *testing.T) {
	handshake := newParkedHandshakes()
	_, conn := startHookedProtocolPeer(t, ProtocolVersion-1, func() { handshake.park(t) })
	for _, want := range []Health{HealthConnecting, HealthIncompatible} {
		result := make(chan error, 1)
		go func() { result <- conn.Connect(t.Context()) }()
		handshake.wait(t)
		got := conn.Health()
		handshake.resume <- struct{}{}
		if err := <-result; err == nil || conn.Health() != HealthIncompatible {
			t.Fatalf("mismatch not reported: %v, health %s", err, conn.Health())
		}
		if got != want {
			t.Fatalf("health during handshake = %s, want %s", got, want)
		}
	}
}

// Editing a remote replaces its dial. A retry still in flight to the old
// address must not write its mismatch over the state saved since.
func TestReplacedRetryDoesNotOverwriteSavedHealth(t *testing.T) {
	for _, tc := range []struct {
		name            string
		connect         bool // the edited remote connects first
		disable         bool // it is then disabled, leaving no dial at all
		health, savedID string
	}{
		{"replaced", true, false, string(HealthConnected), "replacement"},
		{"replaced then disabled", true, true, string(HealthConnected), "replacement"},
		{"edited and disabled", false, true, string(HealthIncompatible), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hellos atomic.Int32
			retry := newParkedHandshakes()
			_, mgr, id := startIncompatibleRemote(t, time.Millisecond, func() {
				if hellos.Add(1) == 2 {
					retry.park(t)
				}
			})
			retry.wait(t)
			saved := func() state.Remote {
				row, err := mgr.store.GetRemote(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				return row
			}
			reg := platforms.NewRegistry()
			reg.Register(&fakePlatform{id: "opencode"})
			token := "tok"
			address := startRealRemote(t, token, "replacement", reg)
			if tc.connect {
				if err := mgr.Update(t.Context(), id, "Box", address, true, &token); err != nil {
					t.Fatal(err)
				}
				testutil.WaitFor(t, waitTimeout, "the new address to be saved as connected", func() bool {
					return saved().LastHealth == string(HealthConnected)
				})
			}
			if tc.disable {
				if err := mgr.Update(t.Context(), id, "Box", address, false, nil); err != nil {
					t.Fatal(err)
				}
			}
			before := saved()
			mgr.Stop() // ends the parked handshake and joins the replaced dial
			after := saved()
			if after.LastHealth != tc.health || after.RemoteID != tc.savedID || after.LastSeen != before.LastSeen {
				t.Fatalf("saved state = %+v, want it unchanged from %+v", after, before)
			}
		})
	}
}
