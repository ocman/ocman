package codexprovider

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/db"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/providerprotocol"
	log "github.com/sirupsen/logrus"
)

type acpChild struct {
	native, parent, root string
	running              bool // observed lifecycle, including a busy event still waiting for the spool
}

type pendingACPChild struct {
	native, parent, root string
	title                *string
	state                *acpexec.SubagentState
}

// ACP v1's subagent extension uses a connection-scoped wrapper, not a native
// thread ID. Decode only this adapter's pinned format, then prove the native
// parent against the read-only app-server before publishing a child identity.
func (a *acpExecution) subagent(ctx context.Context, p acpexec.SubagentNotification) error {
	a.mu.Lock()
	parent, root := p.SessionID, p.SessionID
	if c, ok := a.children[parent]; ok {
		parent, root = c.native, c.root
	}
	knownRoot := a.loaded[root] || a.loading[root]
	child, known := a.children[p.Update.SessionID]
	pendingChild := a.pendingChildren[p.Update.SessionID]
	generation := a.generation
	if !known && pendingChild != nil {
		if pendingChild.parent != parent || pendingChild.root != root {
			a.mu.Unlock()
			return errors.New("codex subagent changed parent")
		}
		if p.Update.Title != nil {
			title := *p.Update.Title
			pendingChild.title = &title
		}
		if p.Update.State != nil {
			state := *p.Update.State
			pendingChild.state = &state
		}
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()
	if !knownRoot {
		return errors.New("codex subagent has an unknown parent")
	}
	if !known {
		prefix, encoded, ok := strings.Cut(p.Update.SessionID, ":subagent:")
		decodedRoot, rootErr := url.PathUnescape(prefix)
		id, err := url.PathUnescape(encoded)
		if !ok || rootErr != nil || err != nil || decodedRoot != root || id == "" || id == parent || id == root {
			return errors.New("invalid Codex ACP subagent identity")
		}
		proofCtx, cancel := context.WithTimeout(ctx, acpSeedTimeout)
		defer cancel()
		native, _, err := a.b.conn(proofCtx)
		if err != nil {
			return err
		}
		thread, err := native.ReadThread(proofCtx, id, false)
		if err != nil {
			if acpHistoryPending(err) {
				// Never block the shared ACP notification dispatcher on retry
				// polling. Finish proof asynchronously under generation fencing.
				a.startChildProof(generation, p.Update.SessionID, id, parent, root, p.Update.Title, p.Update.State)
				return nil
			}
			return err
		}
		child, err = a.publishProvenChild(generation, p.Update.SessionID, id, parent, root, thread, p.Update.Title)
		if err != nil {
			return err
		}
	} else if child.parent != parent || child.root != root {
		return errors.New("codex subagent changed parent")
	}
	return a.applyChildState(p.Update.SessionID, child, p.Update.State)
}

func (a *acpExecution) startChildProof(generation uint64, acpID, id, parent, root string, title *string, state *acpexec.SubagentState) {
	entry := &pendingACPChild{native: id, parent: parent, root: root}
	if title != nil {
		t := *title
		entry.title = &t
	}
	if state != nil {
		s := *state
		entry.state = &s
	}
	a.mu.Lock()
	if a.generation != generation || a.pendingChildren[acpID] != nil {
		a.mu.Unlock()
		return
	}
	a.pendingChildren[acpID] = entry
	a.mu.Unlock()
	go a.retryChildProof(generation, acpID, id, parent, root)
}

func (a *acpExecution) retryChildProof(generation uint64, acpID, id, parent, root string) {
	ctx, cancel := context.WithTimeout(a.b.ctx, acpSeedTimeout)
	defer cancel()
	clearPending := func() {
		a.mu.Lock()
		if a.generation == generation {
			delete(a.pendingChildren, acpID)
			close(a.childChanged)
			a.childChanged = make(chan struct{})
		}
		a.mu.Unlock()
	}
	native, _, err := a.b.conn(ctx)
	if err != nil {
		clearPending()
		log.WithError(err).WithField("session", id).Warn("Codex ACP async subagent proof failed")
		return
	}
	var thread *codexappserver.Thread
	for {
		a.mu.Lock()
		stale := a.generation != generation
		a.mu.Unlock()
		if stale {
			return
		}
		thread, err = native.ReadThread(ctx, id, false)
		if err == nil {
			break
		}
		if !acpHistoryPending(err) {
			clearPending()
			log.WithError(err).WithField("session", id).Warn("Codex ACP async subagent proof failed")
			return
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			clearPending()
			log.WithError(err).WithField("session", id).Warn("Codex ACP async subagent proof timed out")
			return
		case <-timer.C:
		}
	}
	a.mu.Lock()
	if a.generation != generation {
		a.mu.Unlock()
		return
	}
	pending := a.pendingChildren[acpID]
	var title *string
	var state *acpexec.SubagentState
	if pending != nil {
		title, state = pending.title, pending.state
	}
	a.mu.Unlock()
	child, err := a.publishProvenChild(generation, acpID, id, parent, root, thread, title)
	if err != nil {
		clearPending()
		log.WithError(err).WithField("session", id).Warn("Codex ACP async subagent publication failed")
		return
	}
	if err := a.applyChildState(acpID, child, state); err != nil {
		log.WithError(err).WithField("session", id).Warn("Codex ACP async subagent state failed")
	}
}

func (a *acpExecution) publishProvenChild(generation uint64, acpID, id, parent, root string, thread *codexappserver.Thread, title *string) (acpChild, error) {
	if thread.ID != id || thread.ParentThreadID != parent {
		return acpChild{}, errors.New("codex subagent native parent mismatch")
	}
	row := Session(thread)
	if title != nil {
		row.Title = *title
	}
	props, _ := json.Marshal(map[string]any{"sessionID": id, "info": map[string]any{
		"id": id, "parentID": parent, "directory": row.Directory, "title": row.Title,
		"time": map[string]any{"created": row.TimeCreated, "updated": row.TimeUpdated},
	}})
	a.mu.Lock()
	if a.generation != generation {
		a.mu.Unlock()
		return acpChild{}, context.Canceled
	}
	a.mu.Unlock()
	if err := a.b.sup.Publish(providerprotocol.Event{Type: "session.created", Properties: props}, func() {
		a.b.mu.Lock()
		s := a.b.sessionLocked(id)
		s.metadata, s.dir, s.title = row, row.Directory, row.Title
		a.b.mu.Unlock()
	}); err != nil {
		return acpChild{}, err
	}
	child := acpChild{native: id, parent: parent, root: root}
	a.mu.Lock()
	if a.generation != generation {
		a.mu.Unlock()
		return acpChild{}, context.Canceled
	}
	delete(a.pendingChildren, acpID)
	a.children[acpID] = child
	close(a.childChanged)
	a.childChanged = make(chan struct{})
	a.mu.Unlock()
	return child, nil
}

func (a *acpExecution) applyChildState(acpID string, child acpChild, st *acpexec.SubagentState) error {
	if st == nil {
		return nil
	}
	status := db.StatusInterrupted
	switch st.State {
	case "running", "requires_action":
		status = db.StatusBusy
	case "idle":
		status = db.StatusDone
		switch st.StopReason {
		case "error":
			status = db.StatusError
		case "cancelled":
			status = db.StatusInterrupted
		}
	case "unknown": // Lost live observation is not successful completion.
	default:
		return errors.New("unknown Codex subagent state")
	}
	a.mu.Lock()
	child.running = status == db.StatusBusy
	a.children[acpID] = child
	a.mu.Unlock()
	a.b.emit(child.native, "", "session.status", map[string]any{"sessionID": child.native, "status": map[string]any{"type": status}})
	if status != db.StatusBusy {
		a.b.emit(child.native, "", "session.idle", map[string]any{"sessionID": child.native})
	}
	a.b.publicationMu.Lock()
	pending := len(a.b.pending[child.native]) != 0
	a.b.publicationMu.Unlock()
	if pending {
		return errors.New("codex subagent lifecycle could not be persisted")
	}
	return nil
}

// Interactions may outlive the parent's foreground turn. Resolve them through
// the negotiated child mapping, never by treating ACP wrapper IDs as native IDs.
func (a *acpExecution) interactionSession(ctx context.Context, id string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		a.mu.Lock()
		if child, ok := a.children[id]; ok {
			a.mu.Unlock()
			return child.native, true
		}
		prefix, _, wrapped := strings.Cut(id, ":subagent:")
		root, err := url.PathUnescape(prefix)
		pending := wrapped && err == nil && (a.loaded[root] || a.loading[root])
		active, changed := a.turns[id] != nil, a.childChanged
		a.mu.Unlock()
		if !pending {
			return id, active
		}
		// Requests run concurrently with ordered notifications. Wait for a
		// preceding child's proof rather than cancelling a legitimate prompt.
		select {
		case <-changed:
		case <-ctx.Done():
			return id, false
		}
	}
}

// Losing the ACP writer invalidates child observations even if the parent's
// foreground prompt already returned. Never borrow liveness from native history.
func (a *acpExecution) retireChildren(generation uint64) {
	a.startMu.Lock()
	defer a.startMu.Unlock()
	a.retireChildrenLocked(generation)
}

func (a *acpExecution) retireChildrenLocked(generation uint64) {
	a.mu.Lock()
	if a.generation != generation {
		a.mu.Unlock()
		return
	}
	children := make([]acpChild, 0, len(a.children))
	for id, child := range a.children {
		children = append(children, child)
		child.running = false
		a.children[id] = child
	}
	a.mu.Unlock()
	for _, child := range children {
		// Keep this generation's mapping until withdrawn child interactions are
		// durable, just as root turns do before their terminal lifecycle.
		if !a.finishInteractions(child.native) {
			return
		}
		// Queue interruption behind a failed busy write, not merely when busy
		// already reached persisted state. Otherwise recovery could revive it.
		if child.running {
			a.b.emit(child.native, "", "session.status", map[string]any{"sessionID": child.native, "status": map[string]any{"type": db.StatusInterrupted}})
			a.b.emit(child.native, "", "session.idle", map[string]any{"sessionID": child.native})
		}
	}
}
