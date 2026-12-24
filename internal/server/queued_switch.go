package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/queuesvc"
	"github.com/ocman/ocman/internal/sessionhandoff"
	"github.com/ocman/ocman/internal/state"
)

// The same switch path serves HTTP and idle dispatch. Never persist an HTTP
// error body in the queue: it may contain prompt or permission details.
type switchStatus struct {
	status int
	header http.Header
}

func (s *Server) switchValidator(model string) func(platforms.Platform) error {
	return func(p platforms.Platform) error { return s.sessions.ValidateSwitchModel(p, model) }
}

func (w *switchStatus) Header() http.Header       { return w.header }
func (w *switchStatus) WriteHeader(code int)      { w.status = code }
func (*switchStatus) Write(p []byte) (int, error) { return len(p), nil }

func (s *Server) sendQueuedSwitch(ctx context.Context, row state.QueuedMessage, send platforms.SendMessageRequest, reserve func(string, string) error) (plan queuesvc.SwitchDelivery, failure error) {
	m := s.handoffModule()
	a, err := m.Active(ctx, row.SessionID)
	if err != nil {
		return plan, err
	}
	root := cmp.Or(a.Root, row.SessionID)
	unlock, ok := m.Lock(root)
	if !ok {
		return plan, queuesvc.ErrDeferred
	}
	plan.Release = unlock
	a, err = m.Active(ctx, row.SessionID)
	if err != nil {
		return plan, err
	}
	if a.Root != "" && (a.Root != root || a.Binding != row.SessionID || a.Platform != row.Platform || a.AwaitingDelivery()) {
		return plan, queuesvc.ErrDeferred
	}
	ctx = sessionhandoff.WithSegment(ctx, a)
	if row.Platform == row.SwitchTo {
		head, err := s.stateDB.HeadQueuedMessage(ctx, row.Platform, row.SessionID)
		if err != nil {
			return plan, err
		}
		if head == nil || head.ID != row.ID || head.SwitchTo != row.SwitchTo {
			return plan, queuesvc.ErrDeferred
		}
		plan.Send, err = s.prepareSendNow(ctx, row.Platform, send)
		if err == nil {
			err = ctx.Err()
		}
		return plan, switchPreparationError(err)
	}
	// Quote before the switch: it creates a session and stops work, which a
	// side question that isn't answered yet must not cause.
	message, shared, err := s.expandAsides(ctx, row.Platform, root, send)
	if err != nil {
		return plan, switchPreparationError(err)
	}
	send.Message, send.ExpandAsides = message, false
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/api/session/"+root+"/message", nil)
	if err != nil {
		return plan, err
	}
	w := &switchStatus{header: make(http.Header)}
	var preparationErr error
	prepare := func(next sessionhandoff.Segment) (err error) {
		defer func() { preparationErr = err }()
		if err := reserve(next.Platform, next.Binding); err != nil {
			return err
		}
		send.SessionID = next.Binding
		prepared, err := s.prepareSendNow(sessionhandoff.WithSegment(ctx, next), next.Platform, send)
		if err != nil {
			return err
		}
		plan.Send = func(delivery context.Context) error {
			if err := prepared(sessionhandoff.WithSegment(delivery, next)); err != nil {
				return err
			}
			shared(context.WithoutCancel(delivery))
			s.resurfaceAfterUserMessage(next.Platform, next.Binding)
			return nil
		}
		return nil
	}
	_, _, ok = m.SwitchForSend(w, r, sessionhandoff.SwitchRequest{Source: row.Platform, ID: row.SessionID, Target: row.SwitchTo, QueueID: row.ID, Prepare: prepare, Validate: s.switchValidator(row.Model)})
	if !ok {
		if preparationErr != nil {
			return plan, switchPreparationError(preparationErr)
		}
		if w.status == http.StatusTooEarly {
			return plan, queuesvc.ErrDeferred
		}
		return plan, fmt.Errorf("queued platform switch failed (HTTP %d)", w.status)
	}
	return plan, nil
}

func switchPreparationError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return queuesvc.ErrDeferred
	}
	return deferWaitingAside(err)
}
