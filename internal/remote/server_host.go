package remote

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	log "github.com/sirupsen/logrus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (s *Server) GitInfo(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var dirs []string
	if err := unmarshalJSON(req.Payload, &dirs); err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		if err := requireAbsoluteHostPath(dir, "git info directory"); err != nil {
			return nil, err
		}
	}
	return jsonResp(s.host.GitInfo(ctx, dirs))
}
func notFoundStatus[T any](v T, err error) (T, error) {
	if errors.Is(err, git.ErrNotARepo) || errors.Is(err, git.ErrFileNotFound) {
		return v, status.Error(codes.NotFound, err.Error())
	}
	return v, err
}
func (s *Server) ProjectUpstreams(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var args struct {
		Dir string `json:"dir"`
	}
	if err := unmarshalJSON(req.Payload, &args); err != nil {
		return nil, err
	}
	if err := requireAbsoluteHostPath(args.Dir, "project directory"); err != nil {
		return nil, err
	}
	upstreams, err := s.host.ProjectUpstreams(ctx, args.Dir)
	if errors.Is(err, git.ErrNotARepo) {
		return nil, status.Error(codes.NotFound, err.Error())
	}
	if err == nil && upstreams != nil {
		for i := range upstreams.Remotes {
			upstreams.Remotes[i].URL = ""
		}
	}
	return jsonResp(upstreams, err)
}
func (s *Server) FetchPRHead(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var args hostsvc.FetchPRHeadRequest
	if err := unmarshalJSON(req.Payload, &args); err != nil {
		return nil, err
	}
	if err := requireAbsoluteHostPath(args.RepoRoot, "repository root"); err != nil {
		return nil, err
	}
	branch, err := s.host.FetchPRHead(ctx, args)
	return jsonResp(map[string]string{"branch": branch}, err)
}
func requireAbsoluteHostPath(path, label string) error {
	if !filepath.IsAbs(path) {
		return status.Errorf(codes.InvalidArgument, "%s must be absolute", label)
	}
	return nil
}
func (s *Server) CreateWorktreeSession(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var wr hostsvc.WorktreeSessionRequest
	if err := unmarshalJSON(req.Payload, &wr); err != nil {
		return nil, err
	}
	if wr.Platform == "" {
		wr.Platform = string(platforms.OpenCodeID)
	}
	if err := s.validateWorktreeIdentity(wr.Platform, wr.Creation); err != nil {
		return nil, err
	}
	return jsonResp(s.host.CreateWorktreeSession(ctx, wr))
}
func (s *Server) EnsureProjectOpencode(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var er hostsvc.EnsureProjectOpencodeRequest
	if err := unmarshalJSON(req.Payload, &er); err != nil {
		return nil, err
	}
	log.WithField("projectDir", er.ProjectDir).Info("remote: ensure-project-opencode request from hub")
	return jsonResp(s.host.EnsureRuntime(ctx, string(platforms.OpenCodeID), er.ProjectDir))
}
func (s *Server) StopProjectOpencode(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var er hostsvc.EnsureProjectOpencodeRequest
	if err := unmarshalJSON(req.Payload, &er); err != nil {
		return nil, err
	}
	log.WithField("projectDir", er.ProjectDir).Info("remote: stop-project-opencode request from hub")
	return &pb.JsonResp{}, s.host.StopProjectOpencode(ctx, er)
}
func (s *Server) RestartProjectOpencode(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var er hostsvc.EnsureProjectOpencodeRequest
	if err := unmarshalJSON(req.Payload, &er); err != nil {
		return nil, err
	}
	log.WithField("projectDir", er.ProjectDir).Info("remote: restart-project-opencode request from hub")
	return jsonResp(s.host.RestartProjectOpencode(ctx, er))
}
func (s *Server) CloneProject(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var args hostsvc.ProjectClone
	if err := unmarshalJSON(req.Payload, &args); err != nil {
		return nil, err
	}
	if err := requireAbsoluteHostPath(args.Directory, "clone destination"); err != nil {
		return nil, err
	}
	return &pb.JsonResp{}, s.host.CloneProject(ctx, args)
}
func (s *Server) ReloadOpencode(ctx context.Context, _ *pb.CallReq) (*pb.JsonResp, error) {
	err := s.host.ReloadOpencode(ctx)
	var rejection *platforms.UpstreamError
	if errors.As(err, &rejection) {
		payload, _ := json.Marshal(rejection)
		return nil, status.Error(codes.FailedPrecondition, string(payload))
	}
	return &pb.JsonResp{}, svcErr(err)
}
