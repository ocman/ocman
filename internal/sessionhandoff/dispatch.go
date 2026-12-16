package sessionhandoff

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
)

func stagedCopy(route, id, native, text string, created int64) state.QueuedMessage {
	key := sha256.Sum256([]byte(route + "\x00" + id + "\x00" + native))
	return state.QueuedMessage{ID: fmt.Sprintf("qn_%x", key[:16]), Platform: route, SessionID: id, Text: text, CreatedAt: created, Blocked: true, LastError: "Native cancellation unconfirmed. Check the original queue before resending."}
}

// Match provider steering policy: a switch requires a new turn. If the
// current execution cannot restart, hold the request until its idle edge.
func (m *Module) admitSwitch(ctx context.Context, w http.ResponseWriter, req SwitchRequest, from platforms.Platform, d *platforms.SessionDetail, a Segment) bool {
	caps := from.Capabilities().Handoff
	if req.QueueID != "" {
		head, err := m.Store.HeadQueuedMessage(ctx, req.Source, req.ID)
		if err != nil {
			httpx.ServerError(w, "checking queued switch", err)
			return false
		}
		if head == nil || head.ID != req.QueueID || head.SwitchTo != req.Target || d.Session.Status == db.StatusBusy || a.AwaitingDelivery() {
			w.WriteHeader(http.StatusTooEarly)
			return false
		}
		return true
	}
	if !req.Queue && (req.Enqueue == nil || d.Session.Status != db.StatusBusy || caps.InterruptRestart && from.Capabilities().Abort) {
		return true
	}
	if !caps.QueueSwitch || req.Enqueue == nil || a.AwaitingDelivery() {
		http.Error(w, "Cannot queue this switch", http.StatusConflict)
		return false
	}
	if err := req.Enqueue(); err != nil {
		httpx.ServerError(w, "queuing platform switch", err)
		return false
	}
	w.WriteHeader(http.StatusAccepted)
	return false
}

// A deferred prompt never authorizes cancelling work found at dispatch time.
func (inv *inventory) canDrain(w http.ResponseWriter) bool {
	for _, item := range inv.items {
		if item.stop != nil || item.Action == "stop" {
			w.WriteHeader(http.StatusTooEarly)
			return false
		}
	}
	return true
}
