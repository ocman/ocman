package remote

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"sync"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	pb "github.com/ocman/ocman/internal/remote/proto"
	"github.com/ocman/ocman/internal/sessionsvc"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/tasksvc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// Server translates authenticated owner-local RPCs into platform and host
// operations. Mutations use the same sessionsvc service as REST handlers.
type Server struct {
	pb.UnimplementedOcmanServer
	registry                       *platforms.Registry
	sessions                       *sessionsvc.Service
	host                           hostsvc.Host
	inboxStore                     *state.DB
	instanceID                     string
	version                        string
	enrichSession                  func(context.Context, string, string, *platforms.SessionDetail)
	proxyEvents                    func(context.Context, string, string, platforms.Platform, io.Writer, io.Writer, func()) error
	permissionNotificationDeferred func(string, string) bool
	plugins                        PluginHandler
	permissionPolicy               PermissionPolicyHandler
	autoApprove                    AutoApproveHandler
	asides                         AsidesHandler
	managedSettings                ManagedSettingsStore
	pullRequests                   PullRequestHandler
	sidebarWatches                 SidebarWatchReader
	backgroundTasks                tasksvc.Reader
	publishedResources             http.HandlerFunc
	sessionChanges                 func(context.Context, func(string, string, bool) error) error
}

func (s *Server) UsePublishedResources(h http.HandlerFunc) *Server {
	s.publishedResources = h
	return s
}

func (s *Server) UseInboxStore(store *state.DB) *Server { s.inboxStore = store; return s }
func NewServer(registry *platforms.Registry, host hostsvc.Host, instanceID, version string) *Server {
	return &Server{registry: registry, sessions: sessionsvc.New(registry, sessionsvc.Hooks{}), host: host, instanceID: instanceID, version: version}
}
func (s *Server) UseSessions(svc *sessionsvc.Service) *Server { s.sessions = svc; return s }
func (s *Server) UseSessionEnricher(fn func(context.Context, string, string, *platforms.SessionDetail)) *Server {
	s.enrichSession = fn
	return s
}

func (s *Server) UseEventProxy(fn func(context.Context, string, string, platforms.Platform, io.Writer, io.Writer, func()) error) *Server {
	s.proxyEvents = fn
	return s
}
func svcErr(err error) (out error) {
	defer func() {
		if errors.Is(err, platforms.ErrCreationRejected) {
			out = withCreationRejected(out)
		}
		if errors.Is(err, platforms.ErrDeliveryUnconfirmed) {
			out = withDeliveryUnconfirmed(out)
		}
	}()
	if err == nil {
		return nil
	}
	var ve *sessionsvc.ValidationError
	if errors.As(err, &ve) {
		return status.Error(codes.InvalidArgument, ve.Error())
	}
	if errors.Is(err, platforms.ErrNotFound) {
		return status.Error(codes.NotFound, err.Error())
	}
	if errors.Is(err, platforms.ErrPlatformUnreachable) {
		return status.Error(codes.Unavailable, err.Error())
	}
	if errors.Is(err, platforms.ErrHistoryUnavailable) {
		return status.Error(codes.Unavailable, err.Error())
	}
	if errors.Is(err, platforms.ErrUnsupported) {
		return status.Error(codes.Unimplemented, err.Error())
	}
	return err
}
func (s *Server) platformFor(id string) (platforms.Platform, error) {
	if remote, _ := platforms.SplitPlatformID(id); s.registry.CanonicalSessionIDs() && remote != "" {
		return nil, status.Error(codes.InvalidArgument, "remote RPC requires an owner-local platform")
	}
	p, ok := s.registry.Get(platforms.ID(id))
	if !ok {
		return nil, status.Errorf(codes.NotFound, "unknown platform %q", id)
	}
	return p, nil
}
func jsonResp(v any, err error) (*pb.JsonResp, error) {
	if err != nil {
		if errors.Is(err, platforms.ErrHistorySyncing) {
			return nil, status.Error(codes.Unavailable, platforms.ErrHistorySyncing.Error())
		}
		if errors.Is(err, platforms.ErrPlatformUnreachable) {
			return nil, status.Error(codes.Unavailable, err.Error())
		}
		return nil, err
	}
	b, err := marshalJSON(v)
	if err != nil {
		return nil, err
	}
	return &pb.JsonResp{Payload: b}, nil
}
func (s *Server) Hello(ctx context.Context, _ *pb.HelloReq) (*pb.HelloResp, error) {
	_ = grpc.SetHeader(ctx, metadata.Pairs(compressHeader, "gzip"))
	hostname, _ := os.Hostname()
	if !s.registry.CanonicalSessionIDs() {
		// Retryable: the hub reconnects once sessions have Ocman IDs.
		return nil, status.Error(codes.Unavailable, "remote owner is preparing session identities")
	}
	var enabled []string
	for _, entry := range s.registry.Entries() {
		if owner, _ := platforms.SplitPlatformID(string(entry.Key)); owner == "" {
			enabled = append(enabled, string(entry.Key))
		}
	}
	return &pb.HelloResp{ProtocolVersion: ProtocolVersion, InstanceId: s.instanceID, Hostname: hostname, OcmanVersion: s.version, Platforms: enabled}, nil
}

func (s *Server) StreamEvents(req *pb.SessionRef, stream pb.Ocman_StreamEventsServer) error {
	p, err := s.eventPlatformFor(req.Platform, req.SessionId)
	if err != nil {
		return err
	}
	w := &eventStreamWriter{stream: stream}
	raw := &httpx.SSEFrameWriter{Dst: w}
	if s.proxyEvents != nil {
		return s.proxyEvents(stream.Context(), req.Platform, req.SessionId, p, raw, w, func() {})
	}
	return p.ProxyEvents(stream.Context(), req.SessionId, raw, func() {})
}

type eventStreamWriter struct {
	stream pb.Ocman_StreamEventsServer
	mu     sync.Mutex
}

func (w *eventStreamWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	// The upstream buffer may be reused after Write returns.
	chunk := make([]byte, len(p))
	copy(chunk, p)
	if err := w.stream.Send(&pb.EventChunk{Data: chunk}); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *Server) TermWindows(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var args struct {
		Dir string `json:"dir"`
	}
	if err := unmarshalJSON(req.Payload, &args); err != nil {
		return nil, err
	}
	wins, err := s.host.TermWindows(ctx, args.Dir)
	if err != nil {
		return nil, err
	}
	if wins == nil {
		wins = []hostsvc.TermWindow{}
	}
	return jsonResp(wins, nil)
}
func (s *Server) TermCreateWindow(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var args struct {
		Dir string `json:"dir"`
	}
	if err := unmarshalJSON(req.Payload, &args); err != nil {
		return nil, err
	}
	name, err := s.host.TermCreateWindow(ctx, args.Dir)
	return jsonResp(map[string]string{"window": name}, err)
}
func (s *Server) TermKillWindow(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var args struct {
		Dir    string `json:"dir"`
		Window string `json:"window"`
	}
	if err := unmarshalJSON(req.Payload, &args); err != nil {
		return nil, err
	}
	return &pb.JsonResp{}, s.host.TermKillWindow(ctx, args.Dir, args.Window)
}
func (s *Server) TerminalStream(stream pb.Ocman_TerminalStreamServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if first.Open == nil {
		return status.Error(codes.InvalidArgument, "first terminal message must carry open")
	}
	conn := &streamTermConn{stream: stream}
	return s.host.TermAttach(stream.Context(), hostsvc.TermAttachRequest{Dir: first.Open.Dir, Window: first.Open.Window, Readonly: first.Open.Readonly}, conn)
}

type streamTermConn struct{ stream pb.Ocman_TerminalStreamServer }

func (c *streamTermConn) Recv() (hostsvc.TermFrame, error) {
	for {
		msg, err := c.stream.Recv()
		if err != nil {
			return hostsvc.TermFrame{}, err
		}
		if msg.Resize != nil {
			return hostsvc.TermFrame{Resize: &hostsvc.TermSize{Cols: uint16(msg.Resize.Cols), Rows: uint16(msg.Resize.Rows)}}, nil
		}
		if len(msg.Data) > 0 {
			return hostsvc.TermFrame{Data: msg.Data}, nil
		}
	}
}
func (c *streamTermConn) Write(p []byte) error {
	chunk := make([]byte, len(p))
	copy(chunk, p)
	return c.stream.Send(&pb.TermServerMsg{Data: chunk})
}
func (c *streamTermConn) Close() error { return nil }

type projectsRequest struct {
	IncludePrivatePluginSources bool `json:"includePrivatePluginSources"`
}

func (s *Server) Projects(ctx context.Context, req *pb.CallReq) (*pb.JsonResp, error) {
	var opts projectsRequest
	if err := unmarshalJSON(req.GetPayload(), &opts); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid project inventory request")
	}
	projects, err := s.host.Projects(ctx)
	if err != nil {
		return nil, err
	}
	rows := projectIdentities(projects)
	// Older hubs ignore the private marker and would list these as projects.
	if !opts.IncludePrivatePluginSources {
		rows = slices.DeleteFunc(rows, func(p ProjectIdentity) bool {
			return p.PrivatePlugin && p.AssociatedDirectory == ""
		})
	}
	return jsonResp(rows, nil)
}
