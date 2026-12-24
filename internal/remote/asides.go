package remote

import (
	"context"
	"encoding/json"

	"github.com/ocman/ocman/internal/asides"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// maxAsideRequest fits a question and the largest main-conversation snapshot.
const maxAsideRequest = 1 << 20

// AsidesHandler runs a side question operation on owner-local state.
type AsidesHandler func(ctx context.Context, platform string, req asides.Request) (asides.Result, error)

func (s *Server) UseAsides(handler AsidesHandler) *Server {
	s.asides = handler
	return s
}

// Asides serves the hub's side questions. The owner stores and answers them,
// because only it can run a helper on the session's platform connection.
func (s *Server) Asides(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	if s.asides == nil {
		return nil, status.Error(codes.Unimplemented, "side questions unavailable")
	}
	adapter, err := s.platformFor(req.Platform)
	if err != nil {
		return nil, err
	}
	if remoteID, _ := platforms.SplitPlatformID(string(adapter.ID())); remoteID != "" {
		return nil, status.Error(codes.InvalidArgument, "side questions require an owner-local platform")
	}
	var input asides.Request
	if len(req.Payload) > maxAsideRequest || json.Unmarshal(req.Payload, &input) != nil || input.Root == "" || input.Binding == "" {
		return nil, status.Error(codes.InvalidArgument, "invalid side question request")
	}
	if s.registry.CanonicalSessionIDs() {
		if err := validateCanonicalReferences(input.Binding, input.Root, true); err != nil {
			return nil, err
		}
	}
	if _, err := platforms.ReadSessionSummary(ctx, adapter, input.Binding); err != nil {
		return nil, svcErr(err)
	}
	result, err := s.asides(ctx, req.Platform, input)
	return jsonResp(result, svcErr(err))
}

var _ asides.Remote = (*remotePlatform)(nil)

func (p *remotePlatform) Asides(ctx context.Context, req asides.Request) (asides.Result, error) {
	var result asides.Result
	payload, err := p.call(ctx, "Asides", "", req)
	if err != nil {
		return result, remotePlatformError(err)
	}
	return result, json.Unmarshal(payload, &result)
}
