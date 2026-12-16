package sessionhandoff

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	log "github.com/sirupsen/logrus"
)

// stopTurn aborts the running turn only if it is still the confirmed one. A
// turn that ended on its own needs no abort.
func (m *Module) stopTurn(ctx context.Context, from platforms.Platform, route, id, turn string) error {
	d, err := from.Session(ctx, id, historyWindow, 0)
	if err != nil {
		return err
	}
	if d == nil || d.Session == nil {
		return platforms.ErrNotFound
	}
	if d.Session.Status != db.StatusBusy {
		return nil
	}
	if turnID(d) != turn {
		return errTurnChanged
	}
	return m.Sessions.Abort(ctx, route, platforms.AbortRequest{SessionID: id})
}

// stop ends every stoppable item in phase order. Work that already ended is
// not an error.
func (m *Module) stop(ctx context.Context, inv *inventory, route, id string) error {
	for _, item := range inv.items {
		if item.stop == nil {
			continue
		}
		err := item.stop(ctx)
		if err == nil || errors.Is(err, platforms.ErrNotFound) {
			continue
		}
		if errors.Is(err, errTurnChanged) {
			return err
		}
		log.WithError(err).WithFields(log.Fields{"session_id": id, "platform": route, "kind": item.Kind}).Warn("stopping work before a platform switch")
		e := &switchError{http.StatusConflict, fmt.Sprintf("Could not stop %s %q: %v. The conversation did not switch.", item.Kind, item.Description, err)}
		if errors.Is(err, platforms.ErrPlatformUnreachable) || errors.Is(err, platforms.ErrRemoteOffline) {
			e.status = http.StatusServiceUnavailable
		}
		return e
	}
	return nil
}

// remaining re-reads the previous execution and names anything still running
// or held, or "" when it has fully stopped.
func remaining(ctx context.Context, from platforms.Platform, id string) (string, error) {
	d, err := from.Session(ctx, id, 1, 0)
	if err != nil {
		return "", err
	}
	if d == nil || d.Session == nil {
		return "", platforms.ErrNotFound
	}
	if d.Session.Status == db.StatusBusy {
		return "the running turn", nil
	}
	for _, child := range d.SessionTree {
		if child.ID != id && child.Status == db.StatusBusy {
			return "a subagent", nil
		}
	}
	if pending, err := prompts(ctx, from, id); err != nil || len(pending) > 0 {
		return "a permission prompt", err
	}
	if pending, err := from.ListQuestions(ctx, id); err != nil || len(pending) > 0 {
		return "a question", err
	}
	tasks, listed, err := backgroundTasks(ctx, from, id)
	if err != nil || len(tasks) > 0 || !listed && d.Session.BackgroundTaskCount+d.Session.BackgroundServiceCount > 0 {
		return "background work", err
	}
	if controller, ok := from.(platforms.NativeWorkController); ok {
		if work, err := controller.NativeWork(ctx, id); err != nil || len(work) > 0 {
			return "scheduled work", err
		}
	}
	if nq, ok := from.(platforms.NativeQueue); ok {
		held, err := nq.NativeQueued(ctx, id)
		if errors.Is(err, platforms.ErrUnsupported) {
			err = nil
		}
		if err != nil || len(held) > 0 {
			return "a held follow-up", err
		}
	}
	return "", nil
}

// verify waits briefly for status to catch up with the stops. A platform that
// still reports work, or cannot be read, refuses the switch.
func (m *Module) verify(ctx context.Context, from platforms.Platform, route, id string) error {
	deadline := time.Now().Add(cmp.Or(m.settle, settleTimeout))
	for {
		left, err := remaining(ctx, from, id)
		if err != nil {
			log.WithError(err).WithFields(log.Fields{"session_id": id, "platform": route}).Warn("verifying stopped work before a platform switch")
			return unavailable("Could not confirm that %s stopped this session's work. The conversation did not switch.", from.DisplayName())
		}
		if left == "" {
			return nil
		}
		if time.Now().After(deadline) {
			return refuse("%s still reports %s after stopping it. The conversation did not switch.", from.DisplayName(), left)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(settleInterval):
		}
	}
}

// destination picks the execution to continue on: a settled earlier binding on
// the target platform, or none when one must be created. after is the newest
// segment whose context that binding already received.
func (m *Module) destination(ctx context.Context, to platforms.Platform, target, directory string, history []Segment) (Segment, int, error) {
	next := Segment{Platform: target}
	for _, prev := range history {
		if prev.Platform != target {
			continue
		}
		prior, err := to.Session(ctx, prev.Binding, 1, 0)
		if err != nil {
			return next, 0, fmt.Errorf("checking previous session: %w", err)
		}
		ready, err := m.settled(ctx, target, prior)
		if err != nil {
			return next, 0, unavailable("Could not check the destination queue. Retry the switch when connected.")
		}
		if !ready || prior.Session.Directory != directory || prior.TotalMessages != int(prev.End.Int64) {
			return next, 0, refuse("Previous platform session is busy or changed independently")
		}
		next.Binding = prev.Binding
		next.Start = prior.TotalMessages
		// The binding was dormant until this owner read. Include late
		// observations in its previous activation, even on upgraded stores.
		next.FailureStartAt = max(prev.FailureEndAt, failureHistoryCutoff(target, prior.OwnerHistoryAt))
		// Selecting a platform does not mean it received the handoff.
		for _, past := range history {
			if past.Binding == next.Binding && past.Confirmed {
				return next, past.Seq, nil
			}
		}
		return next, -1, nil
	}
	return next, -1, nil
}

var errRunningJob = refuse("Wait for the running job to finish before switching platforms.")

// survey reads the previous execution and lists its work. When the request
// does not confirm exactly that work it answers with a fresh confirmation.
// ok is false when the response has been written.
func (m *Module) survey(ctx context.Context, w http.ResponseWriter, from, to platforms.Platform, req SwitchRequest, a Segment) (*platforms.SessionDetail, *inventory, bool) {
	d, err := from.Session(ctx, req.ID, historyWindow, 0)
	if err != nil {
		httpx.WritePlatformError(w, "reading conversation", err)
		return nil, nil, false
	}
	if d == nil || d.Session == nil || d.Session.ParentID != "" || d.Session.Directory == "" || d.TotalMessages < a.Start {
		http.Error(w, "Only a root session with a working directory can switch platforms", http.StatusConflict)
		return nil, nil, false
	}
	if !m.admitSwitch(ctx, w, req, from, d, a) {
		return nil, nil, false
	}
	inv, err := m.inventory(ctx, from, to, req.Source, req.Target, req.ID, d)
	if req.QueueID != "" && errors.Is(err, errRunningJob) {
		w.WriteHeader(http.StatusTooEarly)
		return nil, nil, false
	}
	if err != nil {
		writeSwitchError(w, err)
		return nil, nil, false
	}
	if req.QueueID != "" {
		return d, inv, inv.canDrain(w)
	}
	if token := inv.token(a.Root, req.ID); len(inv.items) > 0 && req.Confirm != token {
		httpx.WriteJSONStatus(w, http.StatusConflict, platforms.SwitchConfirmation{Code: platforms.SwitchConfirmCode, Token: token, Items: inv.public()})
		return nil, nil, false
	}
	return d, inv, true
}
