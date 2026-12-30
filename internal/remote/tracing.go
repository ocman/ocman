package remote

import (
	"context"
	"path"

	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/stats"

	"github.com/ocman/ocman/internal/httpx"
	pb "github.com/ocman/ocman/internal/remote/proto"
)

// requestIDMetadata carries the hub's request ID, so the logs of both machines
// name the same request. Older builds ignore it.
const requestIDMetadata = "x-ocman-request-id"

func sendRequestID(ctx context.Context) context.Context {
	if id := httpx.RequestID(ctx); id != "" {
		return metadata.AppendToOutgoingContext(ctx, requestIDMetadata, id)
	}
	return ctx
}

func receiveRequestID(ctx context.Context) context.Context {
	if ids := metadata.ValueFromIncomingContext(ctx, requestIDMetadata); len(ids) == 1 {
		return httpx.WithRequestID(ctx, ids[0])
	}
	return ctx
}

func requestIDUnaryClient(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	return invoker(sendRequestID(ctx), method, req, reply, cc, opts...)
}

func requestIDStreamClient(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	return streamer(sendRequestID(ctx), desc, cc, method, opts...)
}

func requestIDUnaryServer(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	return handler(receiveRequestID(ctx), req)
}

type requestIDStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *requestIDStream) Context() context.Context { return s.ctx }

func requestIDStreamServer(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	return handler(srv, &requestIDStream{ServerStream: stream, ctx: receiveRequestID(stream.Context())})
}

// tracedRPC skips streams: they stay open for hours, like the session streams
// the HTTP tracing skips.
func tracedRPC(info *stats.RPCTagInfo) bool {
	name := path.Base(info.FullMethodName)
	for _, stream := range pb.Ocman_ServiceDesc.Streams {
		if stream.StreamName == name {
			return false
		}
	}
	return true
}

func clientTracing() stats.Handler {
	return otelgrpc.NewClientHandler(otelgrpc.WithFilter(tracedRPC))
}

func serverTracing() stats.Handler {
	return otelgrpc.NewServerHandler(otelgrpc.WithFilter(tracedRPC))
}
