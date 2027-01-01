package remote

import (
	"context"
	"errors"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	_ platforms.SessionDisposer = (*remotePlatform)(nil)
	_ platforms.UsageReader     = (*remotePlatform)(nil)
)

func (p *remotePlatform) DisposeSession(ctx context.Context, req platforms.DisposeSessionRequest) error {
	err := p.mutate(ctx, "DisposeSession", req)
	if err == nil {
		p.mu.Lock()
		delete(p.confirmed, req.SessionID)
		p.mu.Unlock()
	}
	return err
}

func (p *remotePlatform) SessionLifecycle(ctx context.Context, sessionID string) (*platforms.SessionLifecycle, error) {
	l, err := jsonCall(ctx, p, "SessionLifecycle", sessionID, nil, &platforms.SessionLifecycle{})
	if status.Code(err) == codes.Unimplemented {
		return nil, errors.Join(platforms.ErrUnsupported, err)
	}
	return l, err
}

func (p *remotePlatform) sessionSummaryCall(ctx context.Context, method, id string) (*db.Session, error) {
	payload, err := p.call(ctx, method, id, nil)
	if err != nil {
		switch status.Code(err) {
		case codes.Unimplemented:
			return nil, errors.Join(platforms.ErrUnsupported, err)
		case codes.Aborted:
			p.conn.noteOwnerError()
			return nil, errors.Join(sessioncatalog.ErrCreating, err)
		}
		return nil, conversationReadError(p.conn, err)
	}
	var dst db.Session
	if err := unmarshalJSON(payload, &dst); err != nil {
		return nil, err
	}
	row, err := canonicalJSONResult(p, &dst)
	if err != nil {
		return nil, err
	}
	row.Platform, row.RemoteID, row.RemoteName = string(p.ID()), p.remoteID(), p.nameFn()
	return p.checkedSummary(row, id)
}

func (p *remotePlatform) SessionSummary(ctx context.Context, id string) (*db.Session, error) {
	return p.sessionSummaryCall(ctx, "SessionSummary", id)
}

func (p *remotePlatform) StoredSessionSummary(ctx context.Context, id string) (*db.Session, error) {
	row, err := p.sessionSummaryCall(ctx, "StoredSessionSummary", id)
	if errors.Is(err, platforms.ErrUnsupported) {
		return p.SessionSummary(ctx, id)
	}
	return row, err
}

func (p *remotePlatform) SessionMetadata(ctx context.Context, id string) (*db.Session, error) {
	return p.sessionSummaryCall(ctx, "SessionMetadata", id)
}

func (s *Server) SessionSummary(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	return handleSessionIdentityRead("platform has no summary read", platforms.SummaryReader.SessionSummary)(s, ctx, req)
}

func (s *Server) StoredSessionSummary(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	return handleSessionIdentityRead("platform has no stored summary read", platforms.StoredSummaryReader.StoredSessionSummary)(s, ctx, req)
}

func (s *Server) SessionMetadata(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	return handleSessionIdentityRead("platform has no metadata read", platforms.SessionMetadataReader.SessionMetadata)(s, ctx, req)
}

func (p *remotePlatform) SessionUsage(ctx context.Context, id string) (map[string]platforms.Usage, error) {
	payload, err := p.call(ctx, "SessionUsage", id, nil)
	if err != nil {
		return nil, remotePlatformError(err)
	}
	var usage map[string]platforms.Usage
	err = unmarshalJSON(payload, &usage)
	return usage, err
}

func (s *Server) SessionUsage(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	if req.SessionId == "" {
		return nil, status.Error(codes.InvalidArgument, "session id is required")
	}
	return handleSessionOptRead("session usage is unsupported", true, platforms.UsageReader.SessionUsage)(s, ctx, req)
}

func (p *remotePlatform) BackgroundTasks(ctx context.Context, id string) (*platforms.BackgroundSnapshot, error) {
	if !p.Capabilities().BackgroundTaskLifecycle {
		return nil, platforms.ErrUnsupported
	}
	return jsonCall(ctx, p, "BackgroundTasks", id, nil, &platforms.BackgroundSnapshot{})
}

func (p *remotePlatform) SetBackgroundLifecycle(ctx context.Context, req platforms.SetBackgroundLifecycleRequest) error {
	if !p.Capabilities().BackgroundTaskLifecycle {
		return platforms.ErrUnsupported
	}
	return p.mutate(ctx, "SetBackgroundLifecycle", req)
}

func (s *Server) BackgroundTasks(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	p, err := s.sessionPlatformFor(req.Platform, req.SessionId)
	if err != nil {
		return nil, err
	}
	manager, ok := p.(platforms.BackgroundTaskManager)
	if !ok || !p.Capabilities().BackgroundTaskLifecycle {
		return nil, svcErr(platforms.ErrUnsupported)
	}
	return jsonResp(manager.BackgroundTasks(ctx, req.SessionId))
}

func (p *remotePlatform) NativePermissionState(ctx context.Context, id string) (*platforms.NativePermissionState, error) {
	if !p.Capabilities().NativeAutoPermission {
		return nil, platforms.ErrUnsupported
	}
	payload, err := p.call(ctx, "NativePermissionState", id, nil)
	if err != nil {
		return nil, remotePlatformError(err)
	}
	var state platforms.NativePermissionState
	return canonicalDecodeResult(p, payload, &state)
}

func (s *Server) NativePermissionState(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	p, err := s.sessionPlatformFor(req.Platform, req.SessionId)
	if err != nil {
		return nil, err
	}
	native, ok := p.(platforms.NativePermissions)
	if !ok || !p.Capabilities().NativeAutoPermission {
		return nil, svcErr(platforms.ErrUnsupported)
	}
	state, err := native.NativePermissionState(ctx, req.SessionId)
	return jsonResp(state, svcErr(err))
}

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
