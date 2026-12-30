package codexprovider

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/db"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
)

// While a goal (/goal) is active, Codex starts turns no prompt asked for.
// codex-acp streams them like any other turn and marks their start and end
// only with its thread status. ocman admits each as a turn of its own.

const (
	// autonomousReconcileTimeout bounds the wait for a self-started turn's
	// native history.
	autonomousReconcileTimeout = 2 * time.Second
	// promptReturnGrace is how long updates that follow a thread's idle status
	// wait for the prompt's response, which the SDK delivers concurrently.
	promptReturnGrace = 100 * time.Millisecond
)

// heldUpdates are a session's updates that arrived while its previous turn was
// still settling. They belong to the turn after it.
type heldUpdates struct {
	list     []acp.SessionNotification
	draining bool
}

// threadStatus is the Codex thread status in u: "active", "idle",
// "systemError", "notLoaded", or "" when u carries none.
func threadStatus(u acp.SessionUpdate) string {
	if u.SessionInfoUpdate == nil {
		return ""
	}
	meta, _ := u.SessionInfoUpdate.Meta.Value()
	var codex struct {
		ThreadStatus struct {
			Type string `json:"type"`
		} `json:"threadStatus"`
	}
	if meta.Get("codex", &codex) != nil {
		return ""
	}
	return codex.ThreadStatus.Type
}

// heldBack queues p when the session's previous turn has not settled yet.
func (a *acpExecution) heldBack(p acp.SessionNotification) bool {
	id := string(p.SessionId)
	a.mu.Lock()
	defer a.mu.Unlock()
	if turn := a.turns[id]; a.held[id] == nil && turn != nil && turn.idle && threadStatus(p.Update) == "active" {
		// Either the prompt has returned and this is a new turn, or the prompt
		// runs several. Its response decides; endTurn recovers a late one.
		a.holdLocked(id)
		time.AfterFunc(promptReturnGrace, func() { a.drain(id) })
	}
	held := a.held[id]
	if held == nil {
		return false
	}
	held.list = append(held.list, p)
	return true
}

// holdLocked requires a.mu.
func (a *acpExecution) holdLocked(id string) {
	if a.held[id] == nil {
		a.held[id] = &heldUpdates{}
	}
}

// endTurn holds later updates back until drain, once turn has settled.
func (a *acpExecution) endTurn(id string, turn *acpTurn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	turn.returned = true
	a.holdLocked(id)
	a.resumeNextLocked(id, turn)
}

// resumeNextLocked replays the start of a turn that began before the prompt's
// response arrived, so that it outlives the prompt. It requires a.mu.
func (a *acpExecution) resumeNextLocked(id string, turn *acpTurn) {
	if turn.next != nil {
		held := a.held[id]
		held.list = append([]acp.SessionNotification{*turn.next}, held.list...)
		turn.next = nil
	}
}

// drain replays held updates in order, stopping when one of them ends a turn.
func (a *acpExecution) drain(id string) {
	a.mu.Lock()
	held := a.held[id]
	if held == nil || held.draining {
		a.mu.Unlock()
		return
	}
	held.draining = true
	for {
		turn := a.turns[id]
		if turn != nil && turn.returned {
			held.draining = false // its settlement drains the rest
			break
		}
		if len(held.list) == 0 {
			delete(a.held, id)
			close(a.childChanged) // interactions wait for the turn they belong to
			a.childChanged = make(chan struct{})
			break
		}
		p := held.list[0]
		held.list = held.list[1:]
		a.mu.Unlock()
		if err := a.apply(p); err != nil {
			a.mu.Lock()
			turn = a.turns[id]
			a.mu.Unlock()
			if turn != nil {
				a.failTurn(id, turn, err)
			}
		}
		a.mu.Lock()
	}
	a.mu.Unlock()
}

// observeStatus admits a turn Codex started itself and ends it.
func (a *acpExecution) observeStatus(id, status string, p acp.SessionNotification) {
	a.mu.Lock()
	turn, c := a.turns[id], a.client
	known := a.loaded[id] || a.loading[id]
	if status != "active" && turn != nil && turn.autonomous && !turn.returned {
		turn.returned, turn.threadFailed = true, status == "systemError"
		a.holdLocked(id)
		close(turn.ended)
	} else if turn != nil && !turn.autonomous {
		switch {
		case status != "active":
			turn.idle, turn.next = true, nil
		case turn.idle:
			turn.idle, turn.next = false, &p
			if turn.returned {
				a.resumeNextLocked(id, turn)
			}
		}
	}
	a.mu.Unlock()
	if status == "active" && turn == nil && known && c != nil {
		a.beginAutonomous(c, id)
	}
}

// admit marks the session busy with turn and gives it the session's updates. It
// reports false when another turn holds the session: a prompt and a turn Codex
// starts itself can arrive together.
func (a *acpExecution) admit(id string, turn *acpTurn) (bool, error) {
	a.admitMu.Lock()
	defer a.admitMu.Unlock()
	a.b.mu.Lock()
	busy := a.b.sessionLocked(id).running
	a.b.mu.Unlock()
	if busy {
		return false, nil
	}
	if err := a.b.sup.BeginTurn(id, func() {
		a.b.mu.Lock()
		defer a.b.mu.Unlock()
		s := a.b.sessionLocked(id)
		s.accepted++
		s.running, s.status, s.view = true, db.StatusBusy, nil
		turn.admission = s.accepted
		turn.conv = &Converter{SessionID: id, ProviderID: s.provider, ModelID: s.model}
		if turn.fresh {
			turn.title = s.title
		}
	}); err != nil {
		return false, err
	}
	a.mu.Lock()
	a.turns[id] = turn
	a.mu.Unlock()
	return true, nil
}

func (a *acpExecution) beginAutonomous(c *acpexec.Client, id string) {
	turn := &acpTurn{items: map[string]*acpItem{}, started: now(), command: true, autonomous: true, ended: make(chan struct{})}
	admitted, err := a.admit(id, turn)
	if err != nil {
		log.WithError(err).WithField("native_session_id", id).Warn("Codex started a turn that could not be admitted")
	}
	if !admitted {
		return // a prompt was admitted first and receives the output
	}
	go a.finishAutonomous(c, id, turn)
}

// finishAutonomous settles turn when Codex reports it idle or the adapter exits.
func (a *acpExecution) finishAutonomous(c *acpexec.Client, id string, turn *acpTurn) {
	lost := false
	select {
	case <-turn.ended:
	case <-c.Done():
		lost = true
		a.endTurn(id, turn)
	case <-a.b.ctx.Done():
	}
	if !a.finishInteractions(id) {
		return // supervisor shutdown never publishes a false completion
	}
	a.mu.Lock()
	cancelled, threadFailed := lost || turn.aborted, turn.threadFailed
	a.mu.Unlock()
	turn.mu.Lock()
	turn.failed = turn.failed || threadFailed
	err := turn.err
	if err == nil && !lost {
		ctx, cancel := context.WithTimeout(a.b.ctx, autonomousReconcileTimeout)
		err = a.reconcile(ctx, id, turn, cancelled)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) {
			// Late history is no failure of the turn: ingestion imports it.
			log.WithError(err).WithField("native_session_id", id).Warn("reconciling a turn Codex started")
			err = nil
		}
	}
	turn.mu.Unlock()
	a.mu.Lock()
	if a.turns[id] == turn {
		delete(a.turns, id)
	}
	a.mu.Unlock()
	a.settle(id, turn, err, cancelled)
	a.drain(id)
}

// nativeTurnOf finds the native turn that holds one of the streamed items. A
// turn without a user message has no other identity ocman can recognize.
func (turn *acpTurn) nativeTurnOf(ctx context.Context, native *codexappserver.Client, id string) (string, error) {
	entries, err := native.ListItems(ctx, id)
	if err != nil {
		if acpHistoryPending(err) {
			err = nil
		}
		return "", err
	}
	for _, entry := range slices.Backward(entries) {
		if turn.items[entry.Item.ID] != nil {
			return entry.TurnID, nil
		}
	}
	return "", nil
}

// replaceLive removes streamed messages that native history groups under an
// earlier item ACP never reported, such as an empty reasoning item.
func (b *backend) replaceLive(id string, conv *Converter) error {
	final := map[string]bool{}
	for _, message := range conv.Messages {
		final[message.ID] = true
	}
	owner := map[string]string{} // live message ID by the item that would name it
	for _, part := range conv.Parts {
		owner["msg_"+strings.TrimPrefix(part.ID, "prt_")] = part.MessageID
	}
	var stale []string
	b.mu.Lock()
	for _, entry := range b.sessionLocked(id).view {
		if message, ok := strings.CutPrefix(entry.key, "m:"); ok && !final[message] && owner[message] != "" {
			stale = append(stale, message)
		}
	}
	b.mu.Unlock()
	for _, message := range stale {
		if err := b.emit(id, "", "message.removed", map[string]any{"sessionID": id, "messageID": message, "replacementID": owner[message]}); err != nil {
			return err
		}
	}
	return nil
}

// forget drops a removed message and its parts from the replayed view.
func (s *session) forget(properties json.RawMessage) {
	var removed struct {
		MessageID string `json:"messageID"`
	}
	_ = json.Unmarshal(properties, &removed)
	s.view = slices.DeleteFunc(s.view, func(entry viewEntry) bool {
		if entry.key == "m:"+removed.MessageID {
			return true
		}
		var p struct {
			Part struct {
				MessageID string `json:"messageID"`
			} `json:"part"`
		}
		return strings.HasPrefix(entry.key, "p:") && json.Unmarshal(entry.event.Properties, &p) == nil && p.Part.MessageID == removed.MessageID
	})
}
