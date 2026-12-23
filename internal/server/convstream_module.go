package server

import (
	"context"
	"io"
	"net/http"
	"os"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/ocman/ocman/internal/autoapprove"
	"github.com/ocman/ocman/internal/convevents"
	"github.com/ocman/ocman/internal/convstream"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionhandoff"
	"github.com/ocman/ocman/internal/telemetry"
)

// convStreamModule serves the Ocman conversation event stream, the only
// per-session browser stream. Its live source is the owner pipeline: local
// sessions run the auto-approve tee and sinks; remote sessions are bridged
// from the owner's forwarded v1 bytes.
func (s *Server) convStreamModule() *convstream.Module {
	return s.convStreamMod.get(func() *convstream.Module {
		return convstream.NewModule(convstream.Deps{
			PublicID: func(ctx context.Context) string { return sessionhandoff.Current(ctx).Root },
			Current:  s.streamExecutionCurrent,
			WithSessionAdapter: func(w http.ResponseWriter, r *http.Request, fn func(http.ResponseWriter, *http.Request, string, platforms.Platform)) {
				if sessionhandoff.Current(r.Context()).Root == "" {
					id := r.PathValue("id")
					r = r.WithContext(sessionhandoff.WithSegment(r.Context(), sessionhandoff.Segment{Root: id, Binding: id}))
				}
				s.withSessionAdapter(w, r, fn)
			},
			Proxy:      s.proxyConversationSource,
			Descendant: s.isDescendantSession,
			MatchHandoff: func(ctx context.Context, key convstream.Key, text string) (int, bool) {
				return s.handoffModule().MatchHandoff(ctx, key.SessionID, text)
			},
			Queue: func(ctx context.Context, key convstream.Key) ([]convevents.QueuedMessage, error) {
				views, err := s.queueModule().Queued(ctx, key.Platform, key.SessionID)
				if err != nil {
					return nil, err
				}
				out := make([]convevents.QueuedMessage, len(views))
				for i, v := range views {
					out[i] = convevents.QueuedMessage(v)
				}
				return out, nil
			},
			Keepalive:       func() time.Duration { return sseKeepaliveInterval },
			CaptureDir:      os.Getenv(convstream.CaptureEnv),
			Trace:           traceSessionStream,
			BeginHealthTurn: s.beginHealthTurn,
		})
	})
}

// proxyConversationSource feeds the hub's v1 mapper. The hub forwards a
// remote's stream without a judge (AD-14) and only observes its git command
// hints; local hints come from the headless auto-approve watcher instead.
func (s *Server) proxyConversationSource(ctx context.Context, sessionID string, adapter platforms.Platform, raw, synthetic io.Writer, flush func()) error {
	if isRemotePlatformID(string(adapter.ID())) {
		platformID := string(adapter.ID())
		tee := &autoapprove.Tee{W: raw, Flush: flush, OnGitCommand: func(id, action string) {
			s.broadcastGitCommand(ctx, platformID, id, action)
		}}
		return adapter.ProxyEvents(ctx, sessionID, tee, flush)
	}
	return s.proxyOwnerSessionEvents(ctx, sessionID, adapter, raw, synthetic, flush)
}

// traceSessionStream gives each conversation stream connection one span and
// counts it as an open SSE connection; otelhttp skips these long-lived routes.
func traceSessionStream(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, span := telemetry.Tracer().Start(r.Context(), "GET /api/session/{id}/stream",
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(
				attribute.String("ocman.session_id", r.PathValue("id")),
				attribute.String("http.route", "/api/session/{id}/stream"),
			),
		)
		defer span.End()
		if sseActiveConnections != nil {
			sseActiveConnections.Add(ctx, 1)
			defer sseActiveConnections.Add(ctx, -1)
		}
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) isDescendantSession(ctx context.Context, root convstream.Key, child string) bool {
	adapter, ok := s.registry.Get(platforms.ID(root.Platform))
	if !ok {
		return false
	}
	seen := map[string]bool{}
	for child != "" && !seen[child] && len(seen) < 256 {
		if child == root.SessionID {
			return true
		}
		seen[child] = true
		row, err := platforms.ReadSessionMetadata(ctx, adapter, child)
		if err != nil || row == nil || row.ID != child {
			return false
		}
		child = row.ParentID
	}
	return false
}

// streamExecutionCurrent reports whether a stream's execution still serves its
// conversation. A read failure keeps the stream rather than dropping clients.
func (s *Server) streamExecutionCurrent(ctx context.Context) bool {
	a := sessionhandoff.Current(ctx)
	if a.Root == "" {
		return true
	}
	now, err := s.handoffModule().Active(ctx, a.Root)
	return err != nil || now.Root == "" || now.Binding == a.Binding && now.Seq == a.Seq
}
