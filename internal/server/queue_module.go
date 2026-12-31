package server

import (
	"context"
	"time"

	"github.com/ocman/ocman/internal/autoapprove"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platformsettings"
	"github.com/ocman/ocman/internal/queuemod"
	"github.com/ocman/ocman/internal/queuesvc"
)

// WithQueueDeliveryReceipts shares suppression for unfinished queue writes
// between backend generations on the same owner.
func (s *Server) WithQueueDeliveryReceipts(receipts *queuesvc.DeliveryReceipts) *Server {
	s.queueDeliveryReceipts = receipts
	return s
}

func (s *Server) queueModule() *queuemod.Module {
	s.queueModOnce.Do(func() {
		d := queuemod.Deps{
			Sessions: func() queuemod.Sessions {
				if s.sessions == nil {
					return nil
				}
				return s.sessions
			},
			Adapter: s.adapterForSession,
			SendNow: func(ctx context.Context, id string, req platforms.SendMessageRequest) error {
				return s.sendNow(platformsettings.DrainContext(ctx), id, req)
			},
			PrepareSend: s.prepareQueuedSend,
			HoldHere:    referencesAsides,
			Recover:     s.recoverSessionRuntime,
			FlushScope:  s.idleQueueScope,
			Broadcast:   s.broadcastGlobalEvent, SessionChanged: s.broadcastSessionChanged,
		}
		if s.stateDB != nil {
			d.Store = s.stateDB
		}
		s.queueMod = queuemod.NewModule(d)
		s.queueMod.Service().WithDeliveryReceipts(s.queueDeliveryReceipts)
		s.queueMod.Service().WithStartGate(func(ctx context.Context, id string) bool { return s.sessionLifecycleModule().QueueBlocked(ctx, id) })
		s.queueMod.Service().WithDeliveryFence(s.fenceQueueDelivery)
		s.queueMod.Service().WithSwitchSender(s.sendQueuedSwitch)
		s.queueMod.Service().WithFailureReason(queuedSendReason)
		s.queueMod.Service().WithAdmission(func(ctx context.Context, id string) (func(), error) { return s.beginConfigTurn(ctx, platforms.ID(id)) })
	})
	return s.queueMod
}

func (s *Server) queueSvc() *queuesvc.Service { return s.queueModule().Service() }
func (s *Server) broadcastQueueUpdated(ctx context.Context, platform, id string) {
	s.queueModule().BroadcastQueueUpdated(ctx, platform, id)
}
func (s *Server) enqueueFollowUp(ctx context.Context, platform string, req platforms.SendMessageRequest) error {
	return s.queueModule().EnqueueFollowUp(ctx, platform, req)
}
func (s *Server) cooldownTimes(ctx context.Context) (time.Duration, time.Duration) {
	return s.queueModule().CooldownTimes(ctx)
}
func (s *Server) onSessionRetry(platform, id string, st autoapprove.SessionStatus) {
	s.queueModule().OnSessionRetry(s.sessionRoute(platform, id), id, st.Next, st.ActionReason)
}

// turnContinuation resolves the route first: quota state is kept per route.
func (s *Server) turnContinuation(ctx context.Context, platform, id string, message db.Message) (continues, quota bool) {
	return s.queueModule().Continuation(ctx, s.sessionRoute(platform, id), id, message)
}
func (s *Server) applyFallNotice(platform string, sess *db.Session) {
	s.queueModule().ApplyFallNotice(platform, sess)
}

// Quota is recorded and the flush admitted before synchronous bus subscribers.
func (s *Server) onSessionIdle(platform, id string) {
	s.broadcastSessionIdle(platform, id)
	if s.stateDB == nil || platform == "" {
		return
	}
	s.applyDeferredArchive(platform, id)
	route := s.sessionRoute(platform, id)
	s.queueModule().OnSessionIdle(route, id)
	s.bus().PublishSessionIdle(s.lifetime(), module.SessionIdle{Platform: platform, Route: route, SessionID: id})
}

// sessionRoute is the registry key serving a session. Lifecycle callbacks name
// a connection's session by platform kind, which is not a key.
func (s *Server) sessionRoute(platform, id string) string {
	if route, ok := s.publicSessionPlatform(platform, id); ok {
		return route
	}
	return platform
}

// idleQueueScope picks the scope an idle edge drains. Messages queued under the
// platform kind, before the session had a connection, go first.
func (s *Server) idleQueueScope(ctx context.Context, route, id string) string {
	if s.registry == nil || s.stateDB == nil {
		return route
	}
	adapter, ok := s.registry.Get(platforms.ID(route))
	if !ok || isRemotePlatformID(route) {
		return route
	}
	kind := eventNativeKind(adapter)
	if kind == route {
		return route
	}
	// Blocked messages stay visible but must not hold back the connection's own.
	if head, err := s.stateDB.HeadQueuedMessage(ctx, kind, id); err == nil && head != nil {
		return kind
	}
	return route
}

// lifetime is the serving context, or Background before Start.
func (s *Server) lifetime() context.Context {
	s.lifetimeMu.Lock()
	defer s.lifetimeMu.Unlock()
	if s.lifetimeCtx == nil {
		return context.Background()
	}
	return s.lifetimeCtx
}

// lifetimeCallTimeout bounds one callback's owner or state.db work when
// the caller has no context of its own.
const lifetimeCallTimeout = 10 * time.Second

// lifetimeCall is a bounded context for callback work that has no caller
// context: it ends with the server, before state.db closes.
func (s *Server) lifetimeCall() (context.Context, context.CancelFunc) {
	return context.WithTimeout(s.lifetime(), lifetimeCallTimeout)
}
