package remote

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/testutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// brokenReadPlatform fails every session read on an otherwise healthy owner.
type brokenReadPlatform struct {
	*fakePlatform
	err error
}

func (p brokenReadPlatform) Session(context.Context, string, int, int) (*platforms.SessionDetail, error) {
	return nil, p.err
}
func (p brokenReadPlatform) Sessions(context.Context, string, int64) ([]db.Session, error) {
	return nil, p.err
}
func (p brokenReadPlatform) SidebarSessions(context.Context, platforms.SidebarQuery) ([]db.Session, error) {
	return nil, p.err
}
func (p brokenReadPlatform) RunningSessionCount(context.Context, platforms.SidebarQuery) (int, error) {
	return 0, p.err
}

// An owner that answered, even with an error, is still connected. Health is
// what the ping loop consults, so one bad session must not drop the machine.
func TestOwnerReadErrorKeepsRemoteConnected(t *testing.T) {
	previous := healthPingInterval
	healthPingInterval = 5 * time.Millisecond
	t.Cleanup(func() { healthPingInterval = previous })

	for name, ownerErr := range map[string]error{
		"plain":       errors.New("parse failure"),
		"unavailable": fmt.Errorf("agent stopped: %w", platforms.ErrPlatformUnreachable),
	} {
		t.Run(name, func(t *testing.T) {
			reg := platforms.NewRegistry()
			reg.Register(brokenReadPlatform{&fakePlatform{id: "opencode"}, ownerErr})
			conn := NewRemoteConn(startOwnedRemote(t, "tok", "owner", reg, "opencode"), "tok")
			if err := conn.Connect(t.Context()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(conn.Close)
			p := newRemotePlatform(conn, "opencode", func() string { return "Box" })
			if _, err := p.checkedSessions([]db.Session{{ID: testSessionID}}, "", 0); err != nil {
				t.Fatal(err)
			}
			reads := map[string]func() error{
				"session":   func() error { _, err := p.Session(t.Context(), testSessionID, 10, 0); return err },
				"inventory": func() error { _, err := p.SessionInventory(t.Context(), ""); return err },
				"sidebar":   func() error { _, err := p.SidebarSessions(t.Context(), platforms.SidebarQuery{}); return err },
				"count":     func() error { _, err := p.RunningSessionCount(t.Context(), platforms.SidebarQuery{}); return err },
				"sessions": func() error {
					// Sessions answers a failure from its last-known rows.
					rows, err := p.Sessions(t.Context(), "", 0)
					if err != nil || len(rows) != 1 || rows[0].ID != testSessionID || !rows[0].Stale {
						t.Errorf("stale fallback = %+v, %v", rows, err)
					}
					return ownerErr
				},
			}
			for read, call := range reads {
				conn.setHealth(HealthConnected)
				if call() == nil {
					t.Errorf("%s: owner error was swallowed", read)
				}
				if got := conn.Health(); got != HealthConnected {
					t.Errorf("%s: health = %s after an owner error", read, got)
				}
			}

			_, _ = p.Session(t.Context(), testSessionID, 10, 0)
			_, dropped := pollConnection(t, conn)
			select {
			case <-dropped:
				t.Error("owner error ended the connection")
			case <-time.After(20 * healthPingInterval):
			}
		})
	}
}

func TestTransportLossMarksRemoteOffline(t *testing.T) {
	reg := platforms.NewRegistry()
	reg.Register(&fakePlatform{id: "opencode"})
	enableOwnerSessions(t, reg)
	ln, err := NewListener(ListenConfig{Addr: "127.0.0.1:0", Token: "tok", TrustedOverlay: true}, NewServer(reg, localStubHost{}, "owner", "test"))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = ln.Serve() }()
	conn := NewRemoteConn("grpc://"+ln.Addr(), "tok")
	if err := conn.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	ln.Stop()
	p := newRemotePlatform(conn, "opencode", func() string { return "Box" })
	if _, err := p.SessionInventory(t.Context(), ""); status.Code(err) != codes.Unavailable {
		t.Fatalf("read after transport loss = %v", err)
	}
	if got := conn.Health(); got != HealthOffline {
		t.Fatalf("health after transport loss = %s", got)
	}
	// Errors that never became a gRPC status carry no proof of a reply.
	conn.setHealth(HealthConnected)
	conn.noteReadError(errors.New("broken"))
	if got := conn.Health(); got != HealthOffline {
		t.Fatalf("health after an unclassified failure = %s", got)
	}
}

// The ping loop may drop the owner while a request still holds an earlier
// reply. Handling that reply must not make the dropped owner available again.
func TestLateOwnerErrorDoesNotReviveADroppedRemote(t *testing.T) {
	tagged, err := ownerReplyInterceptor(t.Context(), nil, nil, func(context.Context, any) (any, error) {
		return nil, status.Error(codes.Unavailable, "agent stopped")
	})
	if tagged != nil || !ownerReplied(err) {
		t.Fatalf("owner reply was not tagged: %v", err)
	}
	seen := time.Unix(1, 0)
	for name, late := range map[string]error{
		"internal":  status.Error(codes.Internal, "parse failure"),
		"tagged":    err,
		"not found": status.Error(codes.NotFound, "purged"),
		"syncing":   status.Error(codes.Unavailable, platforms.ErrHistorySyncing.Error()),
		"history":   status.Error(codes.Unavailable, platforms.ErrHistoryUnavailable.Error()),
	} {
		conn := &RemoteConn{health: HealthOffline, lastSeen: seen}
		if conversationReadError(conn, late) == nil {
			t.Errorf("%s: error was swallowed", name)
		}
		if conn.Health() != HealthOffline || !conn.LastSeen().Equal(seen) {
			t.Errorf("%s: dropped remote became %s", name, conn.Health())
		}
		conn.setHealth(HealthConnected)
		_ = conversationReadError(conn, late)
		if conn.Health() != HealthConnected || conn.LastSeen().Equal(seen) {
			t.Errorf("%s: owner reply did not count as contact", name)
		}
	}
}

// scriptedPingClient answers each ping from a script, then healthily.
type scriptedPingClient struct {
	pb.OcmanClient
	hello, metadata []error
	pings           atomic.Int32
}

func (c *scriptedPingClient) Hello(context.Context, *pb.HelloReq, ...grpc.CallOption) (*pb.HelloResp, error) {
	n := int(c.pings.Add(1)) - 1
	if n < len(c.hello) && c.hello[n] != nil {
		return nil, c.hello[n]
	}
	return &pb.HelloResp{ProtocolVersion: ProtocolVersion, InstanceId: "owner", Platforms: []string{"opencode"}}, nil
}

func (c *scriptedPingClient) Call(context.Context, *pb.CallReq, ...grpc.CallOption) (*pb.JsonResp, error) {
	n := int(c.pings.Load()) - 1
	if n < len(c.metadata) && c.metadata[n] != nil {
		return nil, c.metadata[n]
	}
	return nil, status.Error(codes.Unimplemented, "older owner")
}

func TestPingToleratesOneSlowReplyButNotTransportLoss(t *testing.T) {
	previous := healthPingInterval
	healthPingInterval = time.Millisecond
	t.Cleanup(func() { healthPingInterval = previous })
	slow := status.Error(codes.DeadlineExceeded, "slow owner")
	broken := status.Error(codes.Internal, "database is locked")
	lost := status.Error(codes.Unavailable, "connection refused")
	for _, tc := range []struct {
		name            string
		hello, metadata []error
		drops           int32 // ping that ends the connection; 0 keeps it
	}{
		{"one slow hello", []error{slow}, nil, 0},
		{"slow hellos apart", []error{slow, nil, slow}, nil, 0},
		{"two slow hellos", []error{nil, slow, slow}, nil, 3},
		{"lost transport", []error{lost}, nil, 1},
		{"refused hello", []error{status.Error(codes.Unauthenticated, "bad token")}, nil, 1},
		{"one metadata error", nil, []error{broken}, 0},
		{"two metadata errors", nil, []error{broken, broken}, 2},
		{"metadata transport loss", nil, []error{lost}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &scriptedPingClient{hello: tc.hello, metadata: tc.metadata}
			conn := &RemoteConn{
				conn: new(grpc.ClientConn), client: client, health: HealthConnected, remoteID: "owner",
				platforms:           []string{"opencode"},
				connectionPlatforms: []ConnectionPlatformMetadata{{ID: "opencode", Kind: "opencode", DisplayName: "OpenCode"}},
			}
			_, dropped := pollConnection(t, conn)
			if tc.drops == 0 {
				testutil.WaitFor(t, waitTimeout, "pings after the failure, or a drop", func() bool {
					select {
					case <-dropped:
						return true
					default:
						return client.pings.Load() > 6
					}
				})
				if n := client.pings.Load(); n <= 6 || conn.Health() != HealthConnected {
					t.Fatalf("dropped after ping %d, health %s", n, conn.Health())
				}
				return
			}
			select {
			case <-dropped:
			case <-time.After(waitTimeout):
				t.Fatal("lost connection was kept")
			}
			if n := client.pings.Load(); n != tc.drops || conn.Health() != HealthOffline {
				t.Fatalf("dropped after ping %d, want %d; health %s", n, tc.drops, conn.Health())
			}
		})
	}
}
