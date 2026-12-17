package remote

import (
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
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
	if err := conn.Connect(t.Context()); err == nil {
		t.Fatal("hub connected to an owner without Ocman session IDs")
	}
	if h := conn.Health(); h == HealthIncompatible || h == HealthAuthFailed || h == HealthConnected {
		t.Fatalf("preparing owner is not retryable: %s", h)
	}
	if protocolCompatible(8) {
		t.Fatal("protocol 8 owners address sessions by native ID")
	}
}
