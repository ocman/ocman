package remote

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

type usageTestPlatform struct {
	*fakePlatform
	usage map[string]platforms.Usage
	seen  chan string
	err   error
}

func (p *usageTestPlatform) SessionUsage(_ context.Context, id string) (map[string]platforms.Usage, error) {
	p.seen <- id
	return p.usage, p.err
}

func TestRemoteSessionUsageConnectedOwner(t *testing.T) {
	want := map[string]platforms.Usage{testSessionID: {Cost: 0.5, EstCost: 1, Tokens: platforms.TokenTotals{Input: 10}}, testChildID: {Cost: 0.25, EstCost: 0.5}}
	owner := &usageTestPlatform{fakePlatform: &fakePlatform{id: "opencode"}, usage: want, seen: make(chan string, 1)}
	registry := platforms.NewRegistry()
	registry.Register(owner)
	enableOwnerSessions(t, registry)
	listener, err := NewListener(ListenConfig{Addr: "127.0.0.1:0", Token: "secret", TrustedOverlay: true}, NewServer(registry, localStubHost{}, "owner", "test"))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = listener.Serve() }()
	t.Cleanup(listener.Stop)
	conn := NewRemoteConn("grpc://"+listener.Addr(), "secret")
	if err := conn.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	var adapter platforms.Platform = newRemotePlatform(conn, "opencode", func() string { return "Owner" })
	reader, ok := adapter.(platforms.UsageReader)
	if !ok {
		t.Fatal("connected remote does not implement UsageReader")
	}
	got, err := reader.SessionUsage(t.Context(), testSessionID)
	if err != nil || !reflect.DeepEqual(got, want) || adapter.ID() != "r-owner:opencode" {
		t.Fatalf("usage=%+v, err=%v, platform=%s", got, err, adapter.ID())
	}
	if id := <-owner.seen; id != testSessionID {
		t.Fatalf("owner received %q", id)
	}
	if _, err := reader.SessionUsage(t.Context(), ""); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty session id: %v", err)
	}
	unauthenticated, err := grpc.NewClient(listener.Addr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unauthenticated.Close() })
	if _, err := pb.NewOcmanClient(unauthenticated).Call(t.Context(), &pb.CallReq{Method: "SessionUsage", Platform: "opencode", SessionId: testSessionID}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unauthenticated usage call: %v", err)
	}
	registry.Register(&fakePlatform{id: "opencode"})
	if _, err := reader.SessionUsage(t.Context(), testSessionID); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("unsupported owner: %v", err)
	}
	if _, err := newRemotePlatform(conn, "missing", func() string { return "Owner" }).SessionUsage(t.Context(), testSessionID); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown owner platform: %v", err)
	}
	conn.Close()
	if got, err := reader.SessionUsage(t.Context(), testSessionID); !errors.Is(err, platforms.ErrRemoteOffline) || got != nil {
		t.Fatalf("disconnected owner returned usage: %+v, %v", got, err)
	}
}

func TestRemoteSessionUsageLegacyOwner(t *testing.T) {
	wire := startTestServer(t, "secret", NewServer(platforms.NewRegistry(), localStubHost{}, "owner", "test"))
	conn := &RemoteConn{conn: wire, client: unimplementedClient{pb.NewOcmanClient(wire), "SessionUsage"}, remoteID: "owner", health: HealthConnected}
	adapter := newRemotePlatform(conn, "opencode", func() string { return "Owner" })
	if got, err := adapter.SessionUsage(t.Context(), testSessionID); !errors.Is(err, platforms.ErrUnsupported) || got != nil {
		t.Fatalf("older owner: %+v, %v", got, err)
	}
	if conn.Health() != HealthConnected {
		t.Fatal("older owner was marked offline for a missing optional RPC")
	}
}
