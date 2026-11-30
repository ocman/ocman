package remote

import (
	"context"

	"github.com/ocman/ocman/internal/hostsvc"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"google.golang.org/grpc"
)

func (p *remotePlatform) SkillFiles(ctx context.Context, id string, req hostsvc.SkillFilesRequest) (*hostsvc.SkillFilesResult, error) {
	payload, err := p.conn.call(ctx, &pb.CallReq{Method: "SkillFiles", Platform: p.base, SessionId: id}, req, grpc.MaxCallRecvMsgSize(maxRepoResponseBytes))
	if err != nil {
		return nil, remotePlatformError(err)
	}
	var out hostsvc.SkillFilesResult
	return &out, unmarshalJSON(payload, &out)
}

func (s *Server) SkillFiles(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	p, err := s.sessionPlatformFor(req.Platform, req.SessionId)
	if err != nil {
		return nil, err
	}
	var args hostsvc.SkillFilesRequest
	if err := s.decodeSessionRequest(req, &args); err != nil {
		return nil, err
	}
	result, err := hostsvc.BrowseSessionSkill(ctx, s.host, p, req.SessionId, args)
	return jsonResp(result, svcErr(err))
}
