package server

import (
	"cmp"
	"context"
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

func (w *switchStatus) Header() http.Header       { return w.header }
func (w *switchStatus) WriteHeader(code int)      { w.status = code }
func (*switchStatus) Write(p []byte) (int, error) { return len(p), nil }

func (s *Server) sendQueuedSwitch(ctx context.Context, row state.QueuedMessage, send platforms.SendMessageRequest) error {
	m := s.handoffModule()
	a, err := m.Active(ctx, row.SessionID)
	if err != nil {
		return err
	}
	root := cmp.Or(a.Root, row.SessionID)
	unlock, ok := m.Lock(root)
	if !ok {
		return queuesvc.ErrDeferred
	}
	defer unlock()
	a, err = m.Active(ctx, row.SessionID)
	if err != nil {
		return err
	}
	if a.Root != "" && (a.Root != root || a.Binding != row.SessionID || a.Platform != row.Platform || a.Pending != "") {
		return queuesvc.ErrDeferred
	}
	ctx = sessionhandoff.WithSegment(ctx, a)
	if row.Platform == row.SwitchTo {
		return s.sendNow(ctx, row.Platform, send)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/api/session/"+root+"/message", nil)
	if err != nil {
		return err
	}
	w := &switchStatus{header: make(http.Header)}
	next, _, ok := m.SwitchForSend(w, r, sessionhandoff.SwitchRequest{Source: row.Platform, ID: row.SessionID, Target: row.SwitchTo, QueueID: row.ID})
	if !ok {
		if w.status == http.StatusTooEarly {
			return queuesvc.ErrDeferred
		}
		return fmt.Errorf("queued platform switch failed (HTTP %d)", w.status)
	}
	send.SessionID = next.Binding
	err = s.sendNow(sessionhandoff.WithSegment(ctx, next), next.Platform, send)
	if err != nil {
		return err
	}
	s.resurfaceAfterUserMessage(next.Platform, next.Binding)
	return nil
}
