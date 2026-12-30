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
	running              bool // observed lifecycle
}

type rootProofQueue struct {
	items      []acpexec.SubagentNotification
	parentDone <-chan struct{} // optional immediate-parent proof worker to wait for
	cancel     context.CancelFunc
	done       chan struct{}
}

// ACP v1's subagent extension uses a connection-scoped wrapper, not a native
// thread ID. Decode only this adapter's pinned format, then prove the native
// parent against the read-only app-server before publishing a child identity.
func (a *acpExecution) subagent(ctx context.Context, p acpexec.SubagentNotification) error {
	childKey := p.Update.SessionID
	a.mu.Lock()
	generation := a.generation
	if q := a.proofQueues[childKey]; q != nil {
		// Preserve strict FIFO ordering for this child's updates while its
		// own proof is pending.
		q.items = append(q.items, p)
		a.mu.Unlock()
		return nil
	}
	if parentQ := a.proofQueues[p.SessionID]; parentQ != nil {
		// Order a descendant behind its actual parent's proof without
		// blocking unrelated sibling children.
		a.enqueueSubagentProofLocked(generation, childKey, parentQ.done, p)
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()
	err := a.handleSubagent(ctx, generation, p, false)
	if errors.Is(err, errSubagentProofPending) {
		a.mu.Lock()
		a.enqueueSubagentProofLocked(generation, childKey, nil, p)
		a.mu.Unlock()
		return nil
	}
	return err
}

var errSubagentProofPending = errors.New("codex subagent native proof pending")

// enqueueSubagentProofLocked requires a.mu.
func (a *acpExecution) enqueueSubagentProofLocked(generation uint64, childKey string, parentDone <-chan struct{}, p acpexec.SubagentNotification) {
	if a.generation != generation {
		return
	}
	if q := a.proofQueues[childKey]; q != nil {
		q.items = append(q.items, p)
		return
	}
	qCtx, cancel := context.WithCancel(a.b.ctx)
	done := make(chan struct{})
	q := &rootProofQueue{items: []acpexec.SubagentNotification{p}, parentDone: parentDone, cancel: cancel, done: done}
	a.proofQueues[childKey] = q
	go a.runProofWorker(qCtx, q, childKey, generation)
}

func (a *acpExecution) runProofWorker(ctx context.Context, q *rootProofQueue, childKey string, generation uint64) {
	defer close(q.done)
	defer q.cancel()
	if q.parentDone != nil {
		select {
		case <-q.parentDone:
		case <-ctx.Done():
			a.mu.Lock()
			if a.proofQueues[childKey] == q {
				delete(a.proofQueues, childKey)
			}
			a.mu.Unlock()
			return
		}
	}
	for {
		a.mu.Lock()
		if a.generation != generation || len(q.items) == 0 {
			if a.proofQueues[childKey] == q {
				delete(a.proofQueues, childKey)
			}
			a.mu.Unlock()
			return
		}
		p := q.items[0]
		a.mu.Unlock()
		if err := a.handleSubagent(ctx, generation, p, true); err != nil && !errors.Is(err, context.Canceled) {
			log.WithError(err).WithField("native_session_id", p.Update.SessionID).Warn("Codex ACP async subagent update failed")
		}
		a.mu.Lock()
		if a.generation == generation && len(q.items) > 0 {
			q.items = q.items[1:]
		}
		a.mu.Unlock()
	}
}

func (a *acpExecution) handleSubagent(ctx context.Context, generation uint64, p acpexec.SubagentNotification, retryPending bool) error {
	a.mu.Lock()
	if a.generation != generation {
		a.mu.Unlock()
		return context.Canceled
	}
	parent, root := p.SessionID, p.SessionID
	if c, ok := a.children[parent]; ok {
		parent, root = c.native, c.root
	}
	knownRoot := a.loaded[root] || a.loading[root]
	child, known := a.children[p.Update.SessionID]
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
		var thread *codexappserver.Thread
		for {
			if err := proofCtx.Err(); err != nil {
				return err
			}
			thread, err = native.ReadThread(proofCtx, id, false)
			if err == nil {
				break
			}
			if !acpHistoryPending(err) {
				return err
			}
			if !retryPending {
				return errSubagentProofPending
			}
			timer := time.NewTimer(25 * time.Millisecond)
			select {
			case <-proofCtx.Done():
				timer.Stop()
				return err
			case <-timer.C:
			}
		}
		child, err = a.publishProvenChild(generation, p.Update.SessionID, id, parent, root, thread, p.Update.Title)
		if err != nil {
			return err
		}
	} else if child.parent != parent || child.root != root {
		return errors.New("codex subagent changed parent")
	}
	return a.applyChildState(generation, p.Update.SessionID, child, p.Update.State)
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
	a.children[acpID] = child
	close(a.childChanged)
	a.childChanged = make(chan struct{})
	a.mu.Unlock()
	return child, nil
}

func (a *acpExecution) applyChildState(generation uint64, acpID string, child acpChild, st *acpexec.SubagentState) error {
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
	if a.generation != generation {
		a.mu.Unlock()
		return context.Canceled
	}
	child.running = status == db.StatusBusy
	a.children[acpID] = child
	a.mu.Unlock()
	return a.b.publishChildStatus(child.native, status)
}

// publishChildStatus publishes a subagent's status and, once it ended, its
// idle edge.
func (b *backend) publishChildStatus(id string, status db.SessionStatus) error {
	if err := b.emit(id, "", "session.status", map[string]any{"sessionID": id, "status": map[string]any{"type": status}}); err != nil || status == db.StatusBusy {
		return err
	}
	return b.emit(id, "", "session.idle", map[string]any{"sessionID": id})
}

// Interactions may outlive the parent's foreground turn. Resolve them through
// the negotiated child mapping, never by treating ACP wrapper IDs as native IDs.
func (a *acpExecution) interactionSession(ctx context.Context, id string) (string, bool) {
	proof := time.NewTimer(5 * time.Second)
	defer proof.Stop()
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
		settling := a.held[id] != nil
		a.mu.Unlock()
		if settling {
			// The request belongs to the turn after the one being settled.
			select {
			case <-changed:
				continue
			case <-ctx.Done():
				return id, false
			}
		}
		if !pending {
			return id, active
		}
		// Requests run concurrently with ordered notifications. Wait for a
		// preceding child's proof rather than cancelling a legitimate prompt.
		select {
		case <-changed:
		case <-proof.C:
			return id, false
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
	// Advance generation immediately so any in-flight notification callback
	// from the dead connection cannot enqueue or publish busy after retirement.
	a.generation++
	queues := make([]*rootProofQueue, 0, len(a.proofQueues))
	for _, q := range a.proofQueues {
		queues = append(queues, q)
	}
	a.proofQueues = map[string]*rootProofQueue{}
	a.mu.Unlock()
	for _, q := range queues {
		q.cancel()
	}
	for _, q := range queues {
		<-q.done
	}
	a.mu.Lock()
	children := make([]acpChild, 0, len(a.children))
	for id, child := range a.children {
		children = append(children, child)
		child.running = false
		a.children[id] = child
	}
	a.mu.Unlock()
	for _, child := range children {
		// Keep this generation's mapping until withdrawn child interactions are
		// published, just as root turns do before their terminal lifecycle.
		if !a.finishInteractions(child.native) {
			return
		}
		if child.running {
			if err := a.b.publishChildStatus(child.native, db.StatusInterrupted); err != nil {
				log.WithError(err).WithField("native_session_id", child.native).Error("codex: a subagent's end was refused")
			}
		}
	}
}
