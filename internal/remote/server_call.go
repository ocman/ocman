package remote

import (
	"context"
	"errors"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type callHandler func(*Server, context.Context, *pb.CallReq) (*pb.JsonResp, error)

func handleSessionRead[Resp any](fn func(platforms.Platform, context.Context, string) (Resp, error)) callHandler {
	return func(s *Server, ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
		p, err := s.sessionPlatformFor(req.Platform, req.SessionId)
		if err != nil {
			return nil, err
		}
		return jsonResp(fn(p, ctx, req.SessionId))
	}
}

func handleSessionOptRead[Iface, Resp any](unimplMsg string, mapErr bool, fn func(Iface, context.Context, string) (Resp, error)) callHandler {
	return func(s *Server, ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
		p, err := s.sessionPlatformFor(req.Platform, req.SessionId)
		if err != nil {
			return nil, err
		}
		impl, ok := p.(Iface)
		if !ok {
			if unimplMsg != "" {
				return nil, status.Error(codes.Unimplemented, unimplMsg)
			}
			return nil, svcErr(platforms.ErrUnsupported)
		}
		v, err := fn(impl, ctx, req.SessionId)
		if mapErr {
			return jsonResp(v, svcErr(err))
		}
		return jsonResp(v, err)
	}
}

func handleSessionIdentityRead[Iface, Resp any](unimplMsg string, fn func(Iface, context.Context, string) (Resp, error)) callHandler {
	return func(s *Server, ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
		p, err := s.sessionPlatformFor(req.Platform, req.SessionId)
		if err != nil {
			return nil, err
		}
		impl, ok := p.(Iface)
		if !ok {
			return nil, status.Error(codes.Unimplemented, unimplMsg)
		}
		v, err := fn(impl, ctx, req.SessionId)
		return jsonResp(v, identityRPCError(err))
	}
}

func handleSessionMut[Req any](fn func(*Server, context.Context, string, Req) error) callHandler {
	return func(s *Server, ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
		var in Req
		if err := s.decodeSessionRequest(req, &in); err != nil {
			return nil, err
		}
		return &pb.JsonResp{}, svcErr(fn(s, ctx, req.Platform, in))
	}
}

func handleSessionMutResp[Req, Resp any](fn func(*Server, context.Context, string, Req) (Resp, error)) callHandler {
	return func(s *Server, ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
		var in Req
		if err := s.decodeSessionRequest(req, &in); err != nil {
			return nil, err
		}
		resp, err := fn(s, ctx, req.Platform, in)
		return jsonResp(resp, svcErr(err))
	}
}

func handleHostRead[Req, Resp any](fn func(*Server, context.Context, Req) (Resp, error)) callHandler {
	return func(s *Server, ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
		var in Req
		if err := unmarshalJSON(req.Payload, &in); err != nil {
			return nil, err
		}
		return jsonResp(fn(s, ctx, in))
	}
}

func handleHostExec[Req any](fn func(*Server, context.Context, Req) error) callHandler {
	return func(s *Server, ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
		var in Req
		if err := unmarshalJSON(req.Payload, &in); err != nil {
			return nil, err
		}
		return &pb.JsonResp{}, fn(s, ctx, in)
	}
}

func handleHostNoArg[Resp any](fn func(*Server, context.Context) (Resp, error)) callHandler {
	return func(s *Server, ctx context.Context, _ *pb.CallReq) (*pb.JsonResp, error) {
		return jsonResp(fn(s, ctx))
	}
}

type dirArg struct {
	Dir string `json:"dir"`
}

// callHandlers is the closed set of unary operations served by Call.
var callHandlers = map[string]callHandler{
	"Asides":                  (*Server).Asides,
	"AutoApproveCompare":      (*Server).SessionAutoApprove,
	"ConnectionPlatforms":     (*Server).ConnectionPlatforms,
	"PlatformConnections":     (*Server).PlatformConnections,
	"ApplicationTasks":        (*Server).ApplicationTasks,
	"PullRequestOperation":    (*Server).PullRequestOperation,
	"SessionLifecycle":        handleSessionOptRead("platform has no bounded lifecycle read", false, platforms.LifecycleReader.SessionLifecycle),
	"WorktreeSessions":        (*Server).WorktreeSessions,
	"SessionSummary":          (*Server).SessionSummary,
	"StoredSessionSummary":    (*Server).StoredSessionSummary,
	"SessionMetadata":         (*Server).SessionMetadata,
	"RunningSessionCount":     (*Server).RunningSessionCount,
	"SessionChanges":          handleSessionRead(platforms.Platform.SessionChanges),
	"SessionInfo":             (*Server).SessionInfo,
	"AgentCatalog":            handleSessionRead(platforms.Platform.AgentCatalog),
	"SlashCommands":           handleSessionRead(platforms.Platform.SlashCommands),
	"SkillFiles":              (*Server).SkillFiles,
	"SessionModels":           handleSessionRead(platforms.Platform.SessionModels),
	"DirectoryCatalog":        (*Server).DirectoryCatalog,
	"ListPermissions":         (*Server).ListPermissions,
	"RefreshPermissions":      handleSessionOptRead("platform has no authoritative permission list", false, platforms.PermissionRefresher.RefreshPermissions),
	"ListQuestions":           handleSessionRead(platforms.Platform.ListQuestions),
	"PermissionRules":         handleSessionRead(platforms.Platform.PermissionRules),
	"NativePermissionState":   (*Server).NativePermissionState,
	"SessionPermissionPolicy": (*Server).SessionPermissionPolicy,
	"SessionAutoApprove":      (*Server).SessionAutoApprove,
	"ApplyManagedSettings":    (*Server).ApplyManagedSettings,
	"Capabilities":            (*Server).Capabilities,
	"NativeQueued":            handleSessionOptRead("", true, platforms.NativeQueue.NativeQueued),
	"SessionUsage":            (*Server).SessionUsage,
	"SendMessage":             handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.SendMessageRequest) error { return s.sessions.SendMessage(ctx, p, r) }),
	"ExecuteCommand":          handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.ExecuteCommandRequest) error { return s.sessions.ExecuteCommand(ctx, p, r) }),
	"RunShell":                handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.RunShellRequest) error { return s.sessions.RunShell(ctx, p, r) }),
	"RespondPermission":       (*Server).RespondPermission,
	"RespondQuestion":         handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.RespondQuestionRequest) error { return s.sessions.RespondQuestion(ctx, p, r) }),
	"RejectQuestion":          handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.RejectQuestionRequest) error { return s.sessions.RejectQuestion(ctx, p, r) }),
	"Abort":                   handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.AbortRequest) error { return s.sessions.Abort(ctx, p, r) }),
	"BackgroundTasks":         (*Server).BackgroundTasks,
	"NativeWork":              (*Server).NativeWork,
	"StopNativeWork":          (*Server).StopNativeWork,
	"SetBackgroundLifecycle":  handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.SetBackgroundLifecycleRequest) error { return s.sessions.SetBackgroundLifecycle(ctx, p, r) }),
	"RenameSession":           handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.RenameSessionRequest) error { return s.sessions.Rename(ctx, p, r) }),
	"SetPermissionRules":      handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.SetPermissionRulesRequest) error { return s.sessions.SetPermissionRules(ctx, p, r) }),
	"SetNativePermissionMode": handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.SetPermissionRulesRequest) error { return s.sessions.SetPermissionRules(ctx, p, r) }),
	"Compact":                 handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.CompactRequest) error { return s.sessions.Compact(ctx, p, r) }),
	"ForkSession":             handleSessionMutResp(func(s *Server, ctx context.Context, p string, r platforms.ForkSessionRequest) (*platforms.CreateSessionResponse, error) { return s.sessions.Fork(ctx, p, r) }),
	"MoveSession":             handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.MoveSessionRequest) error { return s.sessions.Move(ctx, p, r) }),
	"CreateSession":           (*Server).CreateSession,
	"CancelNativeQueued":      (*Server).CancelNativeQueued,
	"DisposeSession":          handleSessionMut(func(s *Server, ctx context.Context, p string, r platforms.DisposeSessionRequest) error { return s.sessions.Dispose(ctx, p, r) }),
	"SessionIdentity":         (*Server).SessionIdentity,
	"SessionIdentities":       (*Server).SessionIdentities,
	"GitInfo":                 (*Server).GitInfo,
	"GitDiff": handleHostRead(func(s *Server, ctx context.Context, a struct {
		Dir   string `json:"dir"`
		Force bool   `json:"force"`
	}) (any, error) {
		return s.host.GitDiff(ctx, a.Dir, hostsvc.GitDiffOptions{Force: a.Force})
	}),
	"GitBranches": handleHostRead(func(s *Server, ctx context.Context, a dirArg) ([]string, error) {
		return s.host.GitBranches(ctx, a.Dir)
	}),
	"GitCheckout": handleHostExec(func(s *Server, ctx context.Context, a struct {
		Dir    string `json:"dir"`
		Branch string `json:"branch"`
	}) error {
		return s.host.GitCheckout(ctx, a.Dir, a.Branch)
	}),
	"ListRepoFiles": handleHostRead(func(s *Server, ctx context.Context, a struct {
		Dir     string `json:"dir"`
		Ignored bool   `json:"ignored"`
	}) (any, error) {
		return notFoundStatus(s.host.ListRepoFiles(ctx, a.Dir, a.Ignored))
	}),
	"ReadRepoFile": handleHostRead(func(s *Server, ctx context.Context, a struct {
		Dir     string `json:"dir"`
		Path    string `json:"path"`
		Ignored bool   `json:"ignored"`
	}) (any, error) {
		return notFoundStatus(s.host.ReadRepoFile(ctx, a.Dir, a.Path, a.Ignored))
	}),
	"ProjectUpstreams":      (*Server).ProjectUpstreams,
	"PlanProjectClone":      handleHostRead(func(s *Server, ctx context.Context, a hostsvc.ProjectClone) (*hostsvc.ProjectClone, error) { return s.host.PlanProjectClone(ctx, a) }),
	"CloneProject":          (*Server).CloneProject,
	"CreateOneOffDirectory": handleHostNoArg(func(s *Server, ctx context.Context) (string, error) { return s.host.CreateOneOffDirectory(ctx) }),
	"FetchPRHead":           (*Server).FetchPRHead,
	"ListWorktrees": handleHostRead(func(s *Server, ctx context.Context, a dirArg) (any, error) {
		return notFoundStatus(s.host.ListWorktrees(ctx, a.Dir))
	}),
	"WorktreeDefaultBaseRef": handleHostRead(func(s *Server, ctx context.Context, a dirArg) (map[string]string, error) {
		ref, err := s.host.WorktreeDefaultBaseRef(ctx, a.Dir)
		return map[string]string{"baseRef": ref}, err
	}),
	"CreateWorktreeSession":  (*Server).CreateWorktreeSession,
	"RemoveWorktree":         handleHostExec(func(s *Server, ctx context.Context, a hostsvc.RemoveWorktreeRequest) error { return s.host.RemoveWorktree(ctx, a) }),
	"CleanupWorktree": handleHostExec(func(s *Server, ctx context.Context, a hostsvc.CleanupWorktreeRequest) error {
		host, ok := s.host.(hostsvc.WorktreeMaintenance)
		if !ok {
			return status.Error(codes.Unimplemented, "owner does not support guarded worktree cleanup")
		}
		return host.CleanupWorktree(ctx, a)
	}),
	"RestoreWorktree": handleHostExec(func(s *Server, ctx context.Context, a hostsvc.WorktreeCheckpoint) error {
		host, ok := s.host.(hostsvc.WorktreeMaintenance)
		if !ok {
			return platforms.ErrUnsupported
		}
		return host.RestoreWorktree(ctx, a)
	}),
	"InspectWorktrees": handleHostRead(func(s *Server, ctx context.Context, a dirArg) (any, error) {
		host, ok := s.host.(hostsvc.GuardedWorktrees)
		if !ok {
			return nil, status.Error(codes.Unimplemented, "owner cannot inspect worktrees")
		}
		return notFoundStatus(host.InspectWorktrees(ctx, a.Dir))
	}),
	"RemoveGuardedWorktree": handleHostRead(func(s *Server, ctx context.Context, a hostsvc.WorktreeRemovalRequest) (any, error) {
		host, ok := s.host.(hostsvc.GuardedWorktrees)
		if !ok {
			return nil, status.Error(codes.Unimplemented, "owner cannot enforce worktree removal guards")
		}
		out, err := host.RemoveGuardedWorktree(ctx, a)
		if errors.Is(err, platforms.ErrUnsupported) {
			return nil, status.Error(codes.Unimplemented, "owner cannot enforce worktree removal guards")
		}
		return notFoundStatus(out, err)
	}),
	"EnsureProjectOpencode":  (*Server).EnsureProjectOpencode,
	"EnsureRuntime": handleHostRead(func(s *Server, ctx context.Context, a struct {
		Platform   string `json:"platform"`
		ProjectDir string `json:"projectDir"`
	}) (any, error) {
		return s.host.EnsureRuntime(ctx, a.Platform, a.ProjectDir)
	}),
	"StopProjectOpencode":    (*Server).StopProjectOpencode,
	"RestartProjectOpencode": (*Server).RestartProjectOpencode,
	"ReloadOpencode":         (*Server).ReloadOpencode,
	"ManagedOpencodes":       handleHostNoArg(func(s *Server, ctx context.Context) (any, error) { return s.host.ManagedOpencodes(ctx) }),
	"TmuxSessions":           handleHostNoArg(func(s *Server, ctx context.Context) (any, error) { return s.host.TmuxSessions(ctx) }),
	"HostCapabilities":       handleHostNoArg(func(s *Server, _ context.Context) (any, error) { return s.host.Capabilities().WithLegacyFields(), nil }),
	"InboxItems":             (*Server).InboxItems,
	"ArchivedInboxItems":     (*Server).ArchivedInboxItems,
	"InboxItemPage":          (*Server).InboxItemPage,
	"InboxItem":              (*Server).InboxItem,
	"ArchivedInboxPage":      (*Server).ArchivedInboxPage,
	"MarkInboxItemRead":      (*Server).MarkInboxItemRead,
	"MarkInboxItemUnread":    (*Server).MarkInboxItemUnread,
	"ArchiveInboxItems":      (*Server).ArchiveInboxItems,
	"PluginOperation":        (*Server).PluginOperation,
	"TermWindows":            (*Server).TermWindows,
	"TermCreateWindow":       (*Server).TermCreateWindow,
	"TermKillWindow":         (*Server).TermKillWindow,
	"Projects":               (*Server).Projects,
	"Resources": handleHostNoArg(func(s *Server, ctx context.Context) (hostsvc.ResourceSnapshot, error) {
		viewer, ok := s.host.(hostsvc.ResourceViewer)
		if !ok {
			return hostsvc.ResourceSnapshot{}, status.Error(codes.Unimplemented, "owner does not support resource inspection")
		}
		return viewer.Resources(ctx)
	}),
	"MachineStats": handleHostNoArg(func(s *Server, ctx context.Context) (hostsvc.MachineStats, error) {
		viewer, ok := s.host.(hostsvc.MachineStatsViewer)
		if !ok {
			return hostsvc.MachineStats{}, status.Error(codes.Unimplemented, "owner does not support machine stats")
		}
		return viewer.MachineStats(ctx)
	}),
}

// Call dispatches a unary operation. An unknown method answers
// Unimplemented, as a missing typed RPC did, so client fallbacks still apply.
func (s *Server) Call(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	handler, ok := callHandlers[req.Method]
	if !ok {
		return nil, status.Errorf(codes.Unimplemented, "unknown remote method %q", req.Method)
	}
	return handler(s, ctx, req)
}

// call runs one unary operation on the owner, failing closed with
// ErrRemoteOffline while disconnected. A non-nil args is sent as the JSON
// payload.
func (c *RemoteConn) call(ctx context.Context, req *pb.CallReq, args any, opts ...grpc.CallOption) ([]byte, error) {
	client := c.Client()
	if client == nil {
		return nil, platforms.ErrRemoteOffline
	}
	if args != nil {
		payload, err := marshalJSON(args)
		if err != nil {
			return nil, err
		}
		req.Payload = payload
	}
	resp, err := client.Call(ctx, req, opts...)
	return resp.GetPayload(), err
}
