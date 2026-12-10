package remote

import (
	"context"
	"net"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/stats"

	pb "github.com/ocman/ocman/internal/remote/proto"
)

type compressionStatsHandler struct {
	mu          sync.Mutex
	compression map[string]string
}

func (h *compressionStatsHandler) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context {
	return ctx
}
func (h *compressionStatsHandler) HandleRPC(_ context.Context, s stats.RPCStats) {
	if hdr, ok := s.(*stats.InHeader); ok {
		h.mu.Lock()
		if h.compression == nil {
			h.compression = map[string]string{}
		}
		h.compression[hdr.FullMethod] = hdr.Compression
		h.mu.Unlock()
	}
}
func (h *compressionStatsHandler) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}
func (h *compressionStatsHandler) HandleConn(context.Context, stats.ConnStats) {}

type compressionProbeServer struct {
	pb.UnimplementedOcmanServer
	advertiseGzip bool
}

func (s *compressionProbeServer) Hello(ctx context.Context, _ *pb.HelloReq) (*pb.HelloResp, error) {
	if s.advertiseGzip {
		_ = grpc.SetHeader(ctx, metadata.Pairs(compressHeader, "gzip"))
	}
	return &pb.HelloResp{
		ProtocolVersion: ProtocolVersion,
		InstanceId:      "peer-1",
		Hostname:        "peer-host",
		Platforms:       []string{},
	}, nil
}

func (s *compressionProbeServer) Call(_ context.Context, _ *pb.CallReq) (*pb.JsonResp, error) {
	return &pb.JsonResp{Payload: []byte(`[]`)}, nil
}

func TestRemoteConn_GzipNegotiation(t *testing.T) {
	cases := []struct {
		name         string
		advertise    bool
		wantHelloEnc string
		wantCallEnc  string
	}{
		{
			name:         "legacy peer without gzip stays uncompressed",
			advertise:    false,
			wantHelloEnc: "",
			wantCallEnc:  "",
		},
		{
			name:         "gzip-capable peer uses uncompressed Hello then gzip Call",
			advertise:    true,
			wantHelloEnc: "",
			wantCallEnc:  "gzip",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			t.Cleanup(func() { _ = ln.Close() })

			sh := &compressionStatsHandler{}
			srv := &compressionProbeServer{advertiseGzip: tc.advertise}
			gs := grpc.NewServer(grpc.StatsHandler(sh))
			pb.RegisterOcmanServer(gs, srv)
			go func() { _ = gs.Serve(ln) }()
			t.Cleanup(gs.Stop)

			conn := NewRemoteConn("grpc://"+ln.Addr().String(), "tok")
			t.Cleanup(conn.Close)
			if err := conn.Connect(t.Context()); err != nil {
				t.Fatalf("Connect: %v", err)
			}
			if _, err := conn.Client().Call(t.Context(), &pb.CallReq{Platform: "opencode", Method: "Capabilities"}); err != nil {
				t.Fatalf("Call: %v", err)
			}

			sh.mu.Lock()
			gotHello := sh.compression[pb.Ocman_Hello_FullMethodName]
			gotCall := sh.compression[pb.Ocman_Call_FullMethodName]
			sh.mu.Unlock()
			if gotHello != tc.wantHelloEnc {
				t.Fatalf("Hello compression = %q, want %q", gotHello, tc.wantHelloEnc)
			}
			if gotCall != tc.wantCallEnc {
				t.Fatalf("Call compression = %q, want %q", gotCall, tc.wantCallEnc)
			}
		})
	}
}
