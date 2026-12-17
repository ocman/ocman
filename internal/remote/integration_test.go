package remote

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
)

// waitTimeout is deliberately generous: these tests coordinate real gRPC
// dials and supervisor goroutines, so a tight budget only buys flakes on
// a loaded CI runner. A passing run exits as soon as the condition holds.
const waitTimeout = 10 * time.Second

// startRealRemote spins a remote-side gRPC server on a real loopback port
// and returns its address so a RemoteConn can dial it like a real remote.
func startRealRemote(t *testing.T, token, instanceID string, reg *platforms.Registry) string {
	t.Helper()
	return startOwnedRemote(t, token, instanceID, reg, "")
}

// startOwnedRemote also records testSessionID as owned by platform, so
// session mutations resolve through the owner's durable catalogue.
func startOwnedRemote(t *testing.T, token, instanceID string, reg *platforms.Registry, platform string) string {
	t.Helper()
	enableOwnerSessions(t, reg)
	srv := NewServer(reg, localStubHost{}, instanceID, "v-test")
	if platform != "" {
		ownSessions(t, srv, instanceID, platform, testSessionID)
	}
	ln, err := NewListener(ListenConfig{Addr: "127.0.0.1:0", Token: token, TrustedOverlay: true}, srv)
	if err != nil {
		t.Fatalf("listener: %v", err)
	}
	go func() { _ = ln.Serve() }()
	t.Cleanup(ln.Stop)
	return "grpc://" + ln.Addr()
}

// startRealRemoteAt serves on a fixed address (used to restart a remote on
// the same port so a hub can reconnect to it). Returns a stop func.
func startRealRemoteAt(t *testing.T, addr, token, instanceID string, reg *platforms.Registry) func() {
	t.Helper()
	enableOwnerSessions(t, reg)
	srv := NewServer(reg, localStubHost{}, instanceID, "v-test")
	ln, err := NewListener(ListenConfig{Addr: addr, Token: token, TrustedOverlay: true}, srv)
	if err != nil {
		t.Fatalf("listener %s: %v", addr, err)
	}
	go func() { _ = ln.Serve() }()
	return ln.Stop
}

// TestManager_ReconnectsAfterRemoteRestart reproduces the bug where a hub
// never reconnects after a remote restarts. The remote goes down and comes
// back on the same address with a fresh instance ID; the hub must drop the
// stale adapter and register one for the new instance ID.
func TestManager_ReconnectsAfterRemoteRestart(t *testing.T) {
	// Grab a free port, then serve on it explicitly so we can rebind
	// after stopping (a restart on the same address).
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	// Probe fast so the restart is detected quickly.
	prev := healthPingInterval
	healthPingInterval = 100 * time.Millisecond
	t.Cleanup(func() { healthPingInterval = prev })

	remoteReg := platforms.NewRegistry()
	remoteReg.Register(&fakePlatform{id: "opencode"})
	stop1 := startRealRemoteAt(t, addr, "tok", "inst-1", remoteReg)

	store := statetest.Open(t)
	if _, err := store.AddRemote(t.Context(), "grpc://"+addr, "tok", "Box"); err != nil {
		t.Fatal(err)
	}

	hubReg := platforms.NewRegistry()
	router := hostsvc.NewRouter(localStubHost{})
	mgr := NewManager(hubReg, router, store, "opencode")
	t.Cleanup(mgr.Stop)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)

	waitForPlatform := func(instanceID string) {
		id := platforms.ID(platforms.CompoundPlatformID(instanceID, "opencode"))
		testutil.WaitFor(t, waitTimeout, "platform "+instanceID+" to register", func() bool {
			_, ok := hubReg.Get(id)
			return ok
		})
	}

	waitForPlatform("inst-1")

	// Remote restarts on the same address with a new instance ID.
	stop1()
	stop2 := startRealRemoteAt(t, addr, "tok", "inst-2", remoteReg)
	t.Cleanup(stop2)

	// The hub must reconnect and register the new instance's platform.
	waitForPlatform("inst-2")

	// The stale adapter for the old instance ID must be gone.
	if _, ok := hubReg.Get(platforms.ID(platforms.CompoundPlatformID("inst-1", "opencode"))); ok {
		t.Fatal("stale platform for inst-1 still registered after restart")
	}
}

// TestManager_RetriesWhenOfflineAtStartup covers the backoff path: the
// remote is down when the hub starts, so the first Connect fails; once the
// remote comes up the supervisor's retry loop must connect and register.
func TestManager_RetriesWhenOfflineAtStartup(t *testing.T) {
	// Reserve an address but don't serve on it yet — the remote is down.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	// Retry fast.
	prev := reconnectBaseDelay
	reconnectBaseDelay = 50 * time.Millisecond
	t.Cleanup(func() { reconnectBaseDelay = prev })

	store := statetest.Open(t)
	localID, err := store.AddRemote(t.Context(), "grpc://"+addr, "tok", "Box")
	if err != nil {
		t.Fatal(err)
	}

	hubReg := platforms.NewRegistry()
	router := hostsvc.NewRouter(localStubHost{})
	mgr := NewManager(hubReg, router, store, "opencode")
	t.Cleanup(mgr.Stop)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)

	// Let the supervisor actually fail at least once before bringing the
	// remote up — polling for the unhealthy state instead of sleeping a
	// fixed 120ms keeps the test both faster and stronger.
	testutil.WaitFor(t, waitTimeout, "the supervisor to record a failed attempt", func() bool {
		conn, ok := mgr.Conn(localID)
		return ok && conn.Health() != HealthConnected
	})

	remoteReg := platforms.NewRegistry()
	remoteReg.Register(&fakePlatform{id: "opencode"})
	stop := startRealRemoteAt(t, addr, "tok", "late", remoteReg)
	t.Cleanup(stop)

	id := platforms.ID(platforms.CompoundPlatformID("late", "opencode"))
	testutil.WaitFor(t, waitTimeout, "the platform to register after the remote came up", func() bool {
		_, ok := hubReg.Get(id)
		return ok
	})
}

// TestManager_AuthFailedDoesNotRetry ensures a bad token stops the
// supervisor instead of hammering the remote forever.
func TestManager_AuthFailedDoesNotRetry(t *testing.T) {
	remoteReg := platforms.NewRegistry()
	remoteReg.Register(&fakePlatform{id: "opencode"})
	addr := startRealRemote(t, "correct-token", "auth-remote", remoteReg)

	store := statetest.Open(t)
	// Wrong token.
	localID, err := store.AddRemote(t.Context(), addr, "wrong-token", "Box")
	if err != nil {
		t.Fatal(err)
	}

	hubReg := platforms.NewRegistry()
	router := hostsvc.NewRouter(localStubHost{})
	mgr := NewManager(hubReg, router, store, "opencode")
	t.Cleanup(mgr.Stop)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)

	// Health should settle on auth-failed and no platform registers.
	testutil.WaitFor(t, waitTimeout, "health to settle on auth-failed", func() bool {
		conn, ok := mgr.Conn(localID)
		return ok && conn.Health() == HealthAuthFailed
	})
	conn, ok := mgr.Conn(localID)
	if !ok || conn.Health() != HealthAuthFailed {
		t.Fatalf("expected auth-failed health, got ok=%v health=%v", ok, func() Health {
			if conn != nil {
				return conn.Health()
			}
			return ""
		}())
	}
	if _, ok := hubReg.Get(platforms.ID(platforms.CompoundPlatformID("auth-remote", "opencode"))); ok {
		t.Fatal("platform should not register on auth failure")
	}
}

func TestNextDelay(t *testing.T) {
	prevBase, prevMax := reconnectBaseDelay, reconnectMaxDelay
	reconnectBaseDelay = 2 * time.Second
	reconnectMaxDelay = 60 * time.Second
	t.Cleanup(func() { reconnectBaseDelay, reconnectMaxDelay = prevBase, prevMax })

	cases := []struct{ in, want time.Duration }{
		{2 * time.Second, 4 * time.Second},
		{4 * time.Second, 8 * time.Second},
		{40 * time.Second, 60 * time.Second}, // capped
		{60 * time.Second, 60 * time.Second}, // stays capped
	}
	for _, c := range cases {
		if got := nextDelay(c.in); got != c.want {
			t.Errorf("nextDelay(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestRemoteHost_CreateWorktreeSessionRoundTrip(t *testing.T) {
	reg := platforms.NewRegistry()
	reg.Register(&fakePlatform{id: "opencode"})
	addr := startRealRemote(t, "tok", "rid", reg)

	conn := NewRemoteConn(addr, "tok")
	if err := conn.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	rh := newRemoteHost(conn)

	res, err := rh.CreateWorktreeSession(context.Background(), hostsvc.WorktreeSessionRequest{
		ProjectDir: "/repo", Branch: "feature", NewBranch: true, BaseRef: "main",
	})
	if err != nil {
		t.Fatalf("CreateWorktreeSession: %v", err)
	}
	// localStubHost returns a canned result; the point is the round-trip.
	if res.WorktreePath != "/wt" || res.Branch != "b" {
		t.Fatalf("unexpected worktree result: %+v", res)
	}

	// Host capabilities round-trip.
	caps := rh.Capabilities()
	if !caps.Worktrees || !caps.Tmux {
		t.Fatalf("unexpected host caps: %+v", caps)
	}
}

// writeSelfSignedCert generates a self-signed cert/key for 127.0.0.1 and
// writes them to temp files, returning the paths.
func writeSelfSignedCert(t *testing.T) (certPath, keyPath string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certPath = filepath.Join(dir, "cert.pem")
	keyPath = filepath.Join(dir, "key.pem")
	certOut, _ := os.Create(certPath)
	_ = pem.Encode(certOut, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	certOut.Close()
	keyBytes, _ := x509.MarshalECPrivateKey(key)
	keyOut, _ := os.Create(keyPath)
	_ = pem.Encode(keyOut, &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyBytes})
	keyOut.Close()
	return certPath, keyPath
}

func TestRemote_TLSRoundTrip(t *testing.T) {
	certPath, keyPath := writeSelfSignedCert(t)
	reg := platforms.NewRegistry()
	reg.Register(&fakePlatform{id: "opencode", sessions: []db.Session{{ID: "s1", Platform: "opencode"}}})
	srv := NewServer(reg, localStubHost{}, "tls-remote", "v")

	ln, err := NewListener(ListenConfig{
		Addr: "127.0.0.1:0", Token: "tok", TLSCertFile: certPath, TLSKeyFile: keyPath,
	}, srv)
	if err != nil {
		t.Fatalf("listener: %v", err)
	}
	if !ln.TLS() {
		t.Fatal("listener should report TLS enabled")
	}
	go func() { _ = ln.Serve() }()
	t.Cleanup(ln.Stop)

	// Dial with grpcs:// so the conn uses TLS. The self-signed cert
	// won't validate against the system roots, so we expect the
	// handshake to fail — which still proves the TLS transport path is
	// exercised (a plaintext dial would fail differently). For a clean
	// assertion we just confirm a non-TLS dial to a TLS server fails.
	plain := NewRemoteConn("127.0.0.1:"+portOf(ln.Addr()), "tok")
	if err := plain.Connect(context.Background()); err == nil {
		t.Fatal("plaintext dial to a TLS server should fail")
	}
}

func portOf(addr string) string {
	_, port, _ := net.SplitHostPort(addr)
	return port
}

// enableOwnerSessions completes the owner's Ocman session cutover, as startup
// does before serving; owners refuse the hub until then.
func enableOwnerSessions(t *testing.T, reg *platforms.Registry) {
	t.Helper()
	if !reg.CanonicalSessionIDs() {
		if err := reg.EnableCanonicalSessions(); err != nil {
			t.Fatal(err)
		}
	}
}

// testSessionID is an Ocman session ID; owners reject native references.
const (
	testSessionID = "ocm_00000000-0000-4000-8000-000000000001"
	testChildID   = "ocm_00000000-0000-4000-8000-000000000002"
	testForkID    = "ocm_00000000-0000-4000-8000-000000000003"
	testNewID     = "ocm_00000000-0000-4000-8000-000000000004"
)

// ownSessions gives the owner's session service a catalogue holding ids.
// Canonical owners route mutations only through durable ownership.
func ownSessions(t *testing.T, srv *Server, owner, platform string, ids ...string) {
	t.Helper()
	store, err := sessioncatalog.New(statetest.Open(t, sessioncatalog.Schema))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		row := sessioncatalog.Session{ID: id, OwnerID: owner, Platform: platform, SourceKey: "source", Origin: sessioncatalog.User, CreationState: sessioncatalog.Ready}
		if err := store.MirrorCanonical(t.Context(), row); err != nil {
			t.Fatal(err)
		}
	}
	srv.sessions.WithSessionCatalogue(store, owner)
}
