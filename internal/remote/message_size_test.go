package remote

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A message the hub accepts must also fit the remote's gRPC server, whose
// default limit is 4 MiB.
func TestRemoteSendMessage_AcceptsHubSizedMessages(t *testing.T) {
	fake := &fakePlatform{id: "opencode"}
	registry := platforms.NewRegistry()
	registry.Register(fake)
	enableOwnerSessions(t, registry)
	srv := NewServer(registry, localStubHost{}, "owner", "test")
	ownSessions(t, srv, "owner", "opencode", testSessionID)
	listener, err := NewListener(ListenConfig{Addr: "127.0.0.1:0", Token: "tok", TrustedOverlay: true}, srv)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = listener.Serve() }()
	t.Cleanup(listener.Stop)
	conn := NewRemoteConn("grpc://"+listener.Addr(), "tok")
	if err := conn.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	rp := newRemotePlatform(conn, "opencode", func() string { return "Owner" })

	image := "data:image/png;base64," + strings.Repeat("A", httpx.MaxSendMessageBody-1024)
	for name, req := range map[string]platforms.SendMessageRequest{
		"image": {Images: []platforms.ImageAttachment{{URL: image, Mime: "image/png"}}},
		// HTML escaping would turn each of these into six bytes on the wire.
		"markup": {Message: strings.Repeat("<", httpx.MaxSendMessageBody-1024)},
	} {
		t.Run(name, func(t *testing.T) {
			req.SessionID = testSessionID
			if err := rp.SendMessage(t.Context(), req); err != nil {
				t.Fatalf("SendMessage: %v", err)
			}
			if fake.sent == nil || fake.sent.Message != req.Message || !slices.Equal(fake.sent.Images, req.Images) {
				t.Fatal("remote did not receive the whole message")
			}
		})
	}
}

// Remotes that predate the raised limit still refuse; that is final, not an outage.
func TestSendMessageErrorMapsSizeRefusal(t *testing.T) {
	if err := sendMessageError(status.Error(codes.ResourceExhausted, "received message larger than max")); !errors.Is(err, platforms.ErrMessageTooLarge) {
		t.Fatalf("err = %v, want ErrMessageTooLarge", err)
	}
	if err := sendMessageError(context.DeadlineExceeded); errors.Is(err, platforms.ErrMessageTooLarge) {
		t.Fatal("unrelated error reported as too large")
	}
	if err := sendMessageError(nil); err != nil {
		t.Fatal(err)
	}
}
