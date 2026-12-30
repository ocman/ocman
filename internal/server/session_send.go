package server

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/sessionhandoff"
	log "github.com/sirupsen/logrus"
)

const sendPreparationTimeout = 10 * time.Second

// sendNow is the shared direct-send seam for composer, lifecycle and queue.
func (s *Server) sendNow(ctx context.Context, platformID string, req platforms.SendMessageRequest) error {
	send, err := s.prepareSendNow(ctx, platformID, req)
	if err != nil {
		return err
	}
	return send(ctx)
}

// Read/model preparation uses the caller's cancellable context; the returned
// delivery may use an uncancelled receipt context once a queue admits it.
func (s *Server) prepareSendNow(ctx context.Context, platformID string, req platforms.SendMessageRequest) (func(context.Context) error, error) {
	a := sessionhandoff.Current(ctx)
	root := cmp.Or(a.Root, req.SessionID)
	if a.Root == "" && s.stateDB != nil && identity.IsSessionID(req.SessionID) {
		// Every send dispatches here, including queue drains, so a stale entry
		// or caller cannot reach an execution the conversation left.
		m := s.handoffModule()
		active, err := m.Active(ctx, req.SessionID)
		if err != nil {
			return nil, err
		}
		if active.Root != "" && active.Binding != req.SessionID {
			return nil, sessionhandoff.ErrRetired
		}
		// A first switch has no segment yet: its root is this execution.
		if m.Switching(req.SessionID) || active.Root != "" && m.Switching(active.Root) {
			return nil, sessionhandoff.ErrSwitching
		}
		root = cmp.Or(active.Root, root)
	}
	message, shared, err := s.expandAsides(ctx, platformID, root, req)
	if err != nil {
		return nil, err
	}
	req.Message, req.ExpandAsides = message, false
	send, err := s.prepareHandoffSend(ctx, platformID, a, req)
	if err != nil {
		return nil, err
	}
	return func(delivery context.Context) error {
		if err := send(delivery); err != nil {
			return err
		}
		shared(context.WithoutCancel(delivery))
		return nil
	}, nil
}

// prepareHandoffSend adds the pending switch brief to the first message after
// a platform switch.
func (s *Server) prepareHandoffSend(ctx context.Context, platformID string, a sessionhandoff.Segment, req platforms.SendMessageRequest) (func(context.Context) error, error) {
	if message, ok := a.Enrich(req.SessionID, req.Message, len(req.Images)); ok {
		req.Message = message
		send, err := s.prepareBoundSend(ctx, platformID, req)
		if err != nil {
			return nil, err
		}
		return func(delivery context.Context) error {
			if err := send(delivery); err != nil {
				return err
			}
			if err := s.handoffModule().Delivered(context.WithoutCancel(delivery), a, message); err != nil {
				log.WithError(err).WithField("session_id", a.Root).Error("recording context delivery")
			}
			return nil
		}, nil
	}
	return s.prepareBoundSend(ctx, platformID, req)
}

func (s *Server) prepareBoundSend(ctx context.Context, platformID string, req platforms.SendMessageRequest) (func(context.Context) error, error) {
	read, cancel := context.WithTimeout(ctx, sendPreparationTimeout)
	send, err := s.sessions.PrepareSendMessage(read, platformID, req)
	cancel()
	if err != nil {
		return nil, err
	}
	return func(delivery context.Context) error {
		err := send(delivery)
		// Nothing is replayed on an uncertain response.
		if err == nil || req.Delivery == "queue" || errors.Is(err, platforms.ErrDeliveryUnconfirmed) || !errors.Is(err, platforms.ErrPlatformUnreachable) {
			return err
		}
		// Recovery reads and launches still use the preparation lifetime.
		read, cancel := context.WithTimeout(ctx, sendPreparationTimeout)
		defer cancel()
		if read.Err() != nil || !s.relaunchOpencodeForSession(read, platformID, req.SessionID) {
			return err
		}
		retry, prepareErr := s.sessions.PrepareSendMessage(read, platformID, req)
		if prepareErr != nil {
			return prepareErr
		}
		return retry(delivery)
	}, nil
}

// recoverSessionRuntime is the queue's bounded relaunch.
func (s *Server) recoverSessionRuntime(ctx context.Context, platformID, sessionID string) bool {
	read, cancel := context.WithTimeout(ctx, sendPreparationTimeout)
	defer cancel()
	return s.relaunchOpencodeForSession(read, platformID, sessionID)
}

// Relaunch only on the adapter's owner, never inferred directory ownership.
func (s *Server) relaunchOpencodeForSession(ctx context.Context, platformID, sessionID string) bool {
	adapter, key, ok := s.resolveSessionAdapter(ctx, platformID, sessionID)
	if !ok {
		return false
	}
	detail, err := adapter.Session(ctx, sessionID, 0, 0)
	if err != nil || detail == nil || detail.Session == nil || detail.Session.Directory == "" {
		return false
	}
	dir := projectRootForDirectory(detail.Session.Directory)
	owner, _ := platforms.SplitPlatformID(string(adapter.ID()))
	host, ok := s.router().LookupRemote(owner)
	if !ok {
		log.WithFields(log.Fields{"session_id": sessionID, "remote_id": owner}).Warn("not relaunching opencode: session owner is not connected")
		return false
	}
	_, base := platforms.SplitPlatformID(key)
	res, err := host.EnsureRuntime(ctx, base, dir)
	if err != nil {
		log.WithError(err).WithFields(log.Fields{"session_id": sessionID, "directory": dir}).Warn("relaunching opencode for unreachable session")
		return false
	}
	if res.Launched {
		log.WithFields(log.Fields{"session_id": sessionID, "directory": dir, "endpoint": res.Endpoint}).Info("relaunched opencode for unreachable session")
	}
	return true
}

func (s *Server) adapterForSession(ctx context.Context, platformID, sessionID string) (platforms.Platform, bool) {
	p, _, ok := s.resolveSessionAdapter(ctx, platformID, sessionID)
	return p, ok
}

// resolveSessionAdapter also returns the key the adapter is registered under,
// which host services are looked up by.
func (s *Server) resolveSessionAdapter(ctx context.Context, platformID, sessionID string) (platforms.Platform, string, bool) {
	if s.registry == nil {
		return nil, "", false
	}
	if platformID == "" {
		p, ok := s.registry.PlatformForSession(ctx, sessionID)
		if !ok {
			return nil, "", false
		}
		return p, s.sessionRoute(string(p.ID()), sessionID), true
	}
	if p, ok := s.registry.Get(platforms.ID(platformID)); ok || isRemotePlatformID(platformID) {
		return p, platformID, ok
	}
	// A local platform kind names the session's own connection.
	key := s.sessionRoute(platformID, sessionID)
	p, ok := s.registry.Get(platforms.ID(key))
	return p, key, ok
}
