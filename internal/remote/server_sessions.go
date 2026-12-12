package remote

import (
	"context"
	"encoding/json"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *Server) Sessions(ctx context.Context, req *pb.SessionsReq) (*pb.JsonResp, error) {
	p, err := s.platformFor(req.Platform)
	if err != nil {
		return nil, err
	}
	if len(req.SidebarQuery) > 0 {
		var query platforms.SidebarQuery
		if err := json.Unmarshal(req.SidebarQuery, &query); err != nil {
			return nil, status.Error(codes.InvalidArgument, "invalid sidebar query")
		}
		reader, ok := p.(platforms.SidebarReader)
		if !ok {
			return nil, status.Error(codes.Unimplemented, "compact sidebar unavailable")
		}
		// PR watches persist with this owner; the hub cannot name them.
		if query.Sticky && query.Limit > 0 && query.Offset == 0 && s.sidebarWatches != nil {
			watched, err := s.sidebarWatches(ctx, req.Platform)
			if err != nil {
				return nil, status.Error(codes.Unavailable, "sidebar watches unavailable")
			}
			query.StickyIDs = append(query.StickyIDs, watched...)
		}
		rows, err := reader.SidebarSessions(ctx, query)
		return jsonResp(rows, err)
	}
	rows, err := p.Sessions(ctx, req.Dir, req.Since)
	if err != nil || s.inboxStore == nil {
		return jsonResp(rows, err)
	}
	if err := s.sessions.WaitForRoutineCreation(ctx); err != nil {
		return nil, err
	}
	routineKeys := make([]state.Key, 0, 2*len(rows))
	for i := range rows {
		routineKeys = append(routineKeys, state.Key{Platform: req.Platform, SessionID: rows[i].ID})
		if rows[i].ParentID != "" {
			routineKeys = append(routineKeys, state.Key{Platform: req.Platform, SessionID: rows[i].ParentID})
		}
	}
	routines, err := s.inboxStore.RoutineSessionsFor(ctx, routineKeys)
	if err != nil {
		return nil, err
	}
	rows = append([]db.Session(nil), rows...)
	for i := range rows {
		rows[i].RoutineID = routines[state.Key{Platform: req.Platform, SessionID: rows[i].ID}]
		if rows[i].RoutineID == "" && rows[i].ParentID != "" {
			rows[i].RoutineID = routines[state.Key{Platform: req.Platform, SessionID: rows[i].ParentID}]
		}
	}
	return jsonResp(rows, nil)
}
func (s *Server) Session(ctx context.Context, req *pb.SessionReq) (*pb.JsonResp, error) {
	p, err := s.sessionPlatformFor(req.Platform, req.SessionId)
	if err != nil {
		return nil, err
	}
	if history, ok := p.(platforms.SessionCacheMaintainer); req.RefreshHistory && ok {
		if err := history.RefreshSession(ctx, req.SessionId); err != nil {
			return nil, svcErr(err)
		}
	}
	// Owners return stored history uncomposed. The hub serving the browser
	// composes it once with the stream it relays (convstream.Hub.BeginRead).
	detail, err := p.Session(ctx, req.SessionId, int(req.Limit), int(req.Offset))
	if err == nil && detail != nil && s.enrichSession != nil {
		s.enrichSession(ctx, req.Platform, req.SessionId, detail)
	}
	return jsonResp(detail, svcErr(err))
}
func (s *Server) SessionsInactiveBefore(ctx context.Context, req *pb.CutoffReq) (*pb.JsonResp, error) {
	p, err := s.platformFor(req.Platform)
	if err != nil {
		return nil, err
	}
	return jsonResp(p.SessionsInactiveBefore(ctx, req.Cutoff))
}
func (s *Server) SessionInfo(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	p, err := s.sessionPlatformFor(req.Platform, req.SessionId)
	if err != nil {
		return nil, err
	}
	info, err := p.SessionInfo(ctx, req.SessionId)
	if err != nil || info == nil || s.inboxStore == nil {
		return jsonResp(info, err)
	}
	commits, err := s.inboxStore.ListSessionCommits(ctx, req.Platform, req.SessionId)
	if err != nil {
		return nil, err
	}
	info.CommitCaptureSupported = true
	info.Commits = make([]platforms.SessionCommit, 0, len(commits))
	for _, commit := range commits {
		info.Commits = append(info.Commits, platforms.SessionCommit{
			Order: commit.Order, SHA: commit.SHA, Branch: commit.Branch, Subject: commit.Subject,
			SourceMessageID: commit.SourceMessageID, ToolPartID: commit.ToolPartID,
			ToolCallID: commit.ToolCallID, ObservedAt: commit.ObservedAt,
		})
	}
	return jsonResp(info, nil)
}
func (s *Server) DirectoryCatalog(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	p, err := s.platformFor(req.Platform)
	if err != nil {
		return nil, err
	}
	var in platforms.DirectoryCatalogRequest
	if err := s.decodeSessionRequest(req, &in); err != nil {
		return nil, err
	}
	return jsonResp(p.DirectoryCatalog(ctx, in))
}
func (s *Server) ListPermissions(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	p, err := s.sessionPlatformFor(req.Platform, req.SessionId)
	if err != nil {
		return nil, err
	}
	return jsonResp(s.permissionNotifications(ctx, p, req.SessionId))
}

func (s *Server) Capabilities(_ context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	p, err := s.platformFor(req.Platform)
	if err != nil {
		return nil, err
	}
	return jsonResp(p.Capabilities(), nil)
}
func (s *Server) RespondPermission(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var rr platforms.RespondPermissionRequest
	if err := s.decodeSessionRequest(req, &rr); err != nil {
		return nil, err
	}
	return &pb.JsonResp{}, svcErr(s.sessions.RespondPermission(ctx, req.Platform, rr))
}
func (s *Server) CancelNativeQueued(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var cr platforms.CancelNativeQueuedRequest
	if err := s.decodeSessionRequest(req, &cr); err != nil {
		return nil, err
	}
	p, err := s.platformFor(req.Platform)
	if err != nil {
		return nil, err
	}
	nq, ok := p.(platforms.NativeQueue)
	if !ok {
		return nil, svcErr(platforms.ErrUnsupported)
	}
	return &pb.JsonResp{}, svcErr(nq.CancelNativeQueued(ctx, cr))
}
func (s *Server) CreateSession(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var cr platforms.CreateSessionRequest
	if err := s.decodeSessionRequest(req, &cr); err != nil {
		return nil, err
	}
	log.WithFields(log.Fields{"platform": req.Platform, "directory": cr.Directory}).Info("remote: create session request from hub")
	resp, err := s.sessions.Create(ctx, req.Platform, cr)
	if err != nil {
		log.WithError(err).WithField("directory", cr.Directory).Warn("remote: create session failed")
	}
	return jsonResp(resp, svcErr(err))
}
