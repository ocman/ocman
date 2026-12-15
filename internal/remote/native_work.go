package remote

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
)

var _ platforms.NativeWorkController = (*remotePlatform)(nil)

// NativeWork lists the owner's native work for a session. An owner that
// predates the RPC answers ErrUnsupported; a platform switch must then fail
// closed, because the owner cannot account for running work.
func (p *remotePlatform) NativeWork(ctx context.Context, sessionID string) ([]platforms.NativeWork, error) {
	return sliceCall[platforms.NativeWork](ctx, p, "NativeWork", sessionID)
}

func (p *remotePlatform) StopNativeWork(ctx context.Context, sessionID string, ids []string) error {
	_, err := p.call(ctx, "StopNativeWork", sessionID, ids)
	return remotePlatformError(err)
}

// NativeWork serves the owner's list. A platform without a controller runs
// no native work, so it answers an empty list rather than Unimplemented,
// which the hub reserves for owners too old to report.
func (s *Server) NativeWork(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	p, err := s.sessionPlatformFor(req.Platform, req.SessionId)
	if err != nil {
		return nil, err
	}
	controller, ok := p.(platforms.NativeWorkController)
	if !ok {
		return jsonResp([]platforms.NativeWork{}, nil)
	}
	work, err := controller.NativeWork(ctx, req.SessionId)
	if work == nil {
		work = []platforms.NativeWork{}
	}
	return jsonResp(work, svcErr(err))
}

func (s *Server) StopNativeWork(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	p, err := s.sessionPlatformFor(req.Platform, req.SessionId)
	if err != nil {
		return nil, err
	}
	var ids []string
	if err := unmarshalJSON(req.Payload, &ids); err != nil {
		return nil, err
	}
	controller, ok := p.(platforms.NativeWorkController)
	if !ok {
		if len(ids) == 0 {
			return &pb.JsonResp{}, nil
		}
		return nil, svcErr(platforms.ErrUnsupported)
	}
	return &pb.JsonResp{}, svcErr(controller.StopNativeWork(ctx, req.SessionId, ids))
}
