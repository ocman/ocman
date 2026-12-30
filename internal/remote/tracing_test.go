package remote

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
)

// One request on the hub keeps its ID and trace on the machine that serves it.
func TestRemoteCallsKeepTheRequestIDAndTrace(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	provider, propagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(provider); otel.SetTextMapPropagator(propagator) })

	var mu sync.Mutex
	var seen []context.Context
	record := func(ctx context.Context) { mu.Lock(); defer mu.Unlock(); seen = append(seen, ctx) }
	gs := grpc.NewServer(grpc.StatsHandler(serverTracing()),
		grpc.ChainUnaryInterceptor(requestIDUnaryServer, func(ctx context.Context, _ any, _ *grpc.UnaryServerInfo, _ grpc.UnaryHandler) (any, error) {
			record(ctx)
			return &pb.HelloResp{}, nil
		}),
		grpc.ChainStreamInterceptor(requestIDStreamServer, func(_ any, s grpc.ServerStream, _ *grpc.StreamServerInfo, _ grpc.StreamHandler) error {
			record(s.Context())
			return nil
		}))
	pb.RegisterOcmanServer(gs, NewServer(platforms.NewRegistry(), nil, "test", "test"))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = gs.Serve(ln) }()
	t.Cleanup(gs.Stop)
	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStatsHandler(clientTracing()), grpc.WithChainUnaryInterceptor(requestIDUnaryClient), grpc.WithChainStreamInterceptor(requestIDStreamClient))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	ctx, cancel := context.WithTimeout(httpx.WithRequestID(t.Context(), "abc123def456"), 10*time.Second)
	defer cancel()
	ctx, root := otel.Tracer("test").Start(ctx, "hub request")
	client := pb.NewOcmanClient(conn)
	if _, err := client.Hello(ctx, &pb.HelloReq{ProtocolVersion: ProtocolVersion}); err != nil {
		t.Fatal(err)
	}
	stream, err := client.StreamSessionChanges(ctx, &pb.HelloReq{})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = stream.Recv() // wait for the handler to return
	if _, err := client.Hello(t.Context(), &pb.HelloReq{ProtocolVersion: ProtocolVersion}); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 {
		t.Fatalf("calls = %d", len(seen))
	}
	if httpx.RequestID(seen[0]) != "abc123def456" || httpx.RequestID(seen[1]) != "abc123def456" || httpx.RequestID(seen[2]) != "" {
		t.Fatalf("request IDs = %q %q %q", httpx.RequestID(seen[0]), httpx.RequestID(seen[1]), httpx.RequestID(seen[2]))
	}
	if got := trace.SpanContextFromContext(seen[0]).TraceID(); got != root.SpanContext().TraceID() {
		t.Fatalf("remote trace = %s", got)
	}
	for _, span := range spans.Ended() {
		if span.Name() == "ocman.remote.v1.Ocman/StreamSessionChanges" {
			t.Fatal("a long-lived stream got a span")
		}
	}
}
