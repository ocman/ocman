package remote

import (
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Owners serve the hub only once their sessions are addressed by Ocman ID.
// A preparing owner is retried; it is never marked incompatible.
func TestPreparingOwnerRefusesHelloAndHubRetries(t *testing.T) {
	hello, err := canonicalRPCServer(t).Hello(t.Context(), &pb.HelloReq{})
	if err != nil || hello.ProtocolVersion != ProtocolVersion {
		t.Fatalf("canonical negotiation: %+v %v", hello, err)
	}
	preparing := platforms.NewRegistry()
	preparing.Register(&fakePlatform{id: "opencode"})
	ln, err := NewListener(ListenConfig{Addr: "127.0.0.1:0", Token: "tok", TrustedOverlay: true}, NewServer(preparing, localStubHost{}, "owner", "test"))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = ln.Serve() }()
	t.Cleanup(ln.Stop)
	conn := NewRemoteConn("grpc://"+ln.Addr(), "tok")
	t.Cleanup(conn.Close)
	err = conn.Connect(t.Context())
	if status.Code(errors.Unwrap(err)) != codes.Unavailable && status.Code(err) != codes.Unavailable {
		t.Fatalf("preparing owner did not refuse with Unavailable: %v", err)
	}
	// Offline is what the manager retries; incompatible or auth failures stop it.
	if h := conn.Health(); h != HealthOffline {
		t.Fatalf("preparing owner is not retryable: %s", h)
	}
	// Once the owner addresses sessions by Ocman ID, the next attempt succeeds.
	enableOwnerSessions(t, preparing)
	if err := conn.Connect(t.Context()); err != nil || conn.Health() != HealthConnected {
		t.Fatalf("hub did not connect once the owner was ready: %s %v", conn.Health(), err)
	}
}
