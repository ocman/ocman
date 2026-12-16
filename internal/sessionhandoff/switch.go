package sessionhandoff

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/state"
)

// Mutator is the session service subset a switch uses to stop work and carry
// rules. Session mutations go through it, never straight to an adapter.
type Mutator interface {
	Abort(ctx context.Context, platform string, req platforms.AbortRequest) error
	RespondPermission(ctx context.Context, platform string, req platforms.RespondPermissionRequest) error
	RejectQuestion(ctx context.Context, platform string, req platforms.RejectQuestionRequest) error
	SetPermissionRules(ctx context.Context, platform string, req platforms.SetPermissionRulesRequest) error
	StopNativeWork(ctx context.Context, platform, sessionID string, ids []string) error
}

// SwitchRequest names the active execution a send arrived on and the platform
// the conversation should continue on.
type SwitchRequest struct {
	Validate func(platforms.Platform) error
	Prepare  func(Segment) error
	// Source and ID are the resolved route and core ID of the active execution.
	Source, ID string
	Target     string
	// Confirm is the token of the inventory the user agreed to stop or move.
	Confirm string
	QueueID string
	Enqueue func() error
	Queue   bool
}

// errTurnChanged reports that the running turn is not the one the user agreed
// to stop.
var errTurnChanged = errors.New("the running turn changed")

// ErrSwitching defers sends that do not hold the conversation's mutation lock,
// such as queue drains, while a switch stops the previous platform's work.
var ErrSwitching = errors.New("conversation is switching platforms")

const (
	historyWindow  = 100
	settleTimeout  = 10 * time.Second
	settleInterval = 200 * time.Millisecond
)

// Switching reports whether a switch is stopping work for the conversation
// whose public ID is root.
func (m *Module) Switching(root string) bool {
	_, ok := m.switching.Load(root)
	return ok
}

type switchError struct {
	status int
	msg    string
}

func (e *switchError) Error() string { return e.msg }

func refuse(format string, args ...any) error {
	return &switchError{http.StatusConflict, fmt.Sprintf(format, args...)}
}

func unavailable(format string, args ...any) error {
	return &switchError{http.StatusServiceUnavailable, fmt.Sprintf(format, args...)}
}

func writeSwitchError(w http.ResponseWriter, err error) {
	var refused *switchError
	if errors.As(err, &refused) {
		http.Error(w, refused.msg, refused.status)
		return
	}
	httpx.WritePlatformError(w, "checking work before a platform switch", err)
}

// SwitchForSend moves the conversation to req.Target before a send. It stops
// the previous platform's work after the user confirmed the inventory, moves
// what Ocman holds, records the transfer brief and commits the new binding.
// It returns the segment to send to and whether the platform changed. When ok
// is false the response has been written and nothing was switched.
func (m *Module) SwitchForSend(w http.ResponseWriter, r *http.Request, req SwitchRequest) (next Segment, switched, ok bool) {
	ctx := r.Context()
	owner, _ := platforms.SplitPlatformID(req.Source)
	targetOwner, _ := platforms.SplitPlatformID(req.Target)
	if !identity.IsSessionID(req.ID) || owner != targetOwner || m.Store == nil {
		http.Error(w, "Switching requires an Ocman session on the same machine", http.StatusBadRequest)
		return
	}
	a := Current(ctx)
	if a.Root == "" {
		a = Segment{Root: req.ID, Binding: req.ID, Platform: req.Source}
	}
	if req.Target == req.Source {
		return a, false, true
	}
	from, found := m.Lookup(platforms.ID(req.Source))
	to, available := m.Lookup(platforms.ID(req.Target))
	if !found || !available || !to.Capabilities().Composer || !from.Capabilities().Handoff.Supported || !to.Capabilities().Handoff.Supported || m.Sessions == nil {
		http.Error(w, "Platform unavailable", http.StatusServiceUnavailable)
		return
	}
	if req.Validate != nil && req.Validate(to) != nil {
		http.Error(w, "Invalid destination model", http.StatusBadRequest)
		return
	}
	// Hold queue admission, drains and native follow-ups off the old execution
	// until the new binding is committed. A first switch's root is this
	// execution, so it fences the same key as admission before any segment.
	// Deliveries already admitted finish first; the inventory sees their turn.
	end, err := m.beginSwitch(ctx, a.Root)
	if err != nil {
		writeSwitchError(w, err)
		return
	}
	defer end()
	d, inv, surveyed := m.survey(ctx, w, from, to, req, a)
	if !surveyed {
		return
	}
	history, err := m.closed(ctx, a.Root)
	if err != nil {
		httpx.ServerError(w, "reading session bindings", err)
		return
	}
	next, after, err := m.destination(ctx, to, req.Target, d.Session.Directory, history)
	if err != nil {
		writeSwitchError(w, err)
		return
	}

	brief, err := m.prepareBrief(ctx, from, a, d, after, to.Capabilities().Handoff, inv.section(from.DisplayName()))
	if err != nil {
		httpx.WritePlatformError(w, "building conversation history", err)
		return
	}
	if err := m.stop(ctx, inv, req.Source, req.ID); err != nil {
		if errors.Is(err, errTurnChanged) {
			// Ask again about the work running now.
			req.Confirm = ""
			if _, _, surveyed := m.survey(ctx, w, from, to, req, a); surveyed {
				http.Error(w, "The conversation changed while switching. Send again to switch.", http.StatusConflict)
			}
			return
		}
		writeSwitchError(w, err)
		return
	}
	if err := m.verify(ctx, from, req.Source, req.ID); err != nil {
		writeSwitchError(w, err)
		return
	}
	// Read again so the brief includes the interrupted turn's last output.
	if d, err = from.Session(ctx, req.ID, historyWindow, 0); err != nil {
		httpx.WritePlatformError(w, "reading conversation", err)
		return
	}
	count := d.TotalMessages
	a.FailureEndAt = failureHistoryCutoff(req.Source, d.OwnerHistoryAt)
	next.Pending = brief(d)
	if next.Binding == "" {
		created, err := m.Create(w, r, req.Target, platforms.CreateSessionRequest{Directory: d.Session.Directory, Title: d.Session.Title, Creation: &platforms.CreationIdentity{Origin: "user", RequestKey: fmt.Sprintf("handoff:%s:%d:%s", a.Root, a.Seq+1, req.Target)}})
		if err != nil {
			httpx.WritePlatformError(w, "starting destination", err)
			return
		}
		if created == nil {
			return
		}
		if !identity.IsSessionID(created.ID) || created.ID == a.Root {
			http.Error(w, "Invalid destination identity", http.StatusConflict)
			return
		}
		next.Binding = created.ID
	}
	// Rules reach the destination before it becomes active, so it never runs
	// under looser permissions than the conversation had.
	if inv.rules != nil {
		if err := m.Sessions.SetPermissionRules(ctx, req.Target, platforms.SetPermissionRulesRequest{SessionID: next.Binding, Rules: inv.rules}); err != nil {
			httpx.WritePlatformError(w, "copying permission rules to the destination", err)
			return
		}
	}
	if inv.autoApprove != nil {
		if _, _, err := m.AutoApprove(ctx, req.Target, next.Binding, inv.autoApprove); err != nil {
			httpx.WritePlatformError(w, "copying auto-approve to the destination", err)
			return
		}
	}
	next.Root, next.Seq = a.Root, a.Seq+1
	if req.Prepare != nil {
		if err := req.Prepare(next); err != nil {
			httpx.WritePlatformError(w, "preparing destination message", err)
			return
		}
	}
	moved := 0
	linksMoved := func() {}
	src, dst := state.Key{Platform: req.Source, SessionID: req.ID}, state.Key{Platform: req.Target, SessionID: next.Binding}
	err = m.commit(ctx, a, next, count, func(ctx context.Context, tx *sql.Tx) error {
		if err := state.ClaimSwitchTx(ctx, tx, req.QueueID, src, req.Target); err != nil {
			return err
		}
		moved, err = state.MoveQueuedMessagesTx(ctx, tx, src, dst, func(q *state.QueuedMessage) {
			carrySelections(from, to, req.Source, req.Target, q)
		})
		if err != nil || m.Switched == nil {
			return err
		}
		bindings := []string{a.Root, a.Binding, next.Binding}
		for _, prev := range history {
			bindings = append(bindings, prev.Binding)
		}
		linksMoved, err = m.Switched(ctx, tx, a.Root, req.Target, bindings)
		return err
	})
	if err != nil {
		httpx.ServerError(w, "saving platform switch", err)
		return
	}
	if moved > 0 && m.QueueChanged != nil {
		m.QueueChanged(ctx, req.Source, req.ID)
		m.QueueChanged(ctx, req.Target, next.Binding)
	}
	if linksMoved != nil {
		linksMoved()
	}
	return next, true, true
}
