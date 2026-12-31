package acpbackend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/providersupervisor"
)

// This file holds the execution of agents with Agent.Replay. Loading a session
// before a turn tells how many messages it has, so live messages carry the IDs
// ingestion stores and never have to be matched to history by their text.

// replayCloseTimeout bounds session/close, which the agent answers at once.
const replayCloseTimeout = 2 * time.Second

// replaySettleTimeout bounds reading a finished turn back.
const replaySettleTimeout = 5 * time.Second

type replayState struct {
	open   bool // the session is open in session.client
	loader *acpexec.ReplayConverter
}

// noHistory stands in for a native history, which replaying agents don't need.
type noHistory struct{}

func (noHistory) HistorySnapshot(context.Context, string) (*db.HistorySnapshot, error) {
	return nil, platforms.ErrUnsupported
}
func (noHistory) Close() error { return nil }

// userID is the ID of the turn's live user message.
func (b *backend) userID(s *session, t *turn) string {
	if b.opts.Agent.Replay != nil {
		return acpexec.MessageID(s.id, t.first)
	}
	return t.prefix + ":user"
}

// busyError explains a session that another program has open.
func (b *backend) busyError(err error) error {
	if r := b.opts.Agent.Replay; r != nil && r.Busy != nil && r.Busy(err) {
		return providersupervisor.WithStatus(http.StatusConflict,
			fmt.Errorf("this session is open in another %s program; close it there and try again", b.opts.Agent.Name))
	}
	return err
}

// openReplay opens s in c for a turn and records where its messages start.
func (b *backend) openReplay(ctx context.Context, s *session, c *acpexec.Client, t *turn) error {
	t.baseline = baseline{known: true}
	replayed, err := b.load(ctx, s, c, nil)
	if err == nil {
		t.first = replayed.Len()
		if s.unclaimed {
			s.created = startedAt(replayed)
		}
		return nil
	}
	if busy := b.busyError(err); !errors.Is(busy, err) {
		return busy
	}
	// A replay that is still arriving must not reach the next load.
	b.closeReplay(s, c)
	_ = c.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if missing := b.opts.Agent.Replay.Missing; missing != nil && missing(err) {
		return refused("this session no longer exists in " + b.opts.Agent.Name)
	}
	// Only the code: the agent's text is not meant for the user.
	reason := ""
	if rpc := (*acp.RequestError)(nil); errors.As(err, &rpc) {
		reason = fmt.Sprintf(" (error %d)", rpc.Code)
	}
	slog.Warn("Opening agent session", "platform", b.opts.Agent.ID, "native_session_id", s.id, "error_type", errorType(err))
	return refused(fmt.Sprintf("%s could not open this session%s", b.opts.Agent.Name, reason))
}

// startedAt is the time of a session's first message, or now without one.
func startedAt(replayed *acpexec.ReplayConverter) int64 {
	if messages, _, _, _ := replayed.Build(); len(messages) != 0 {
		return messages[0].TimeCreated
	}
	return time.Now().UnixMilli()
}

// load opens s in c and collects its replayed messages. Nil servers connect
// the session to Ocman's own.
func (b *backend) load(ctx context.Context, s *session, c *acpexec.Client, servers []acp.McpServer) (*acpexec.ReplayConverter, error) {
	replayed := acpexec.NewReplayConverter(s.id, time.Now().UnixMilli())
	b.mu.Lock()
	s.replay.loader = replayed
	b.mu.Unlock()
	_, err := c.LoadSession(ctx, acp.LoadSessionRequest{SessionId: acp.SessionId(s.id), Cwd: s.dir, McpServers: servers})
	b.mu.Lock()
	defer b.mu.Unlock()
	s.replay.loader = nil
	if err != nil {
		// A load that failed otherwise may still have opened the session.
		s.replay.open = s.replay.open || errors.Is(b.busyError(err), err)
		return nil, err
	}
	s.replay.open = true
	return replayed, nil
}

// loadReplayed hands p to a running load and reports whether there was one.
func (b *backend) loadReplayed(s *session, p acp.SessionNotification) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s.replay.loader == nil || p.SessionId != acp.SessionId(s.id) {
		return false
	}
	if origin := b.opts.Agent.Replay.Origin; origin != nil {
		s.replay.loader.SetOrigin(origin(p))
	}
	s.replay.loader.Apply(p.Update)
	return true
}

// closeReplay releases s, so another process can open it, and keeps c for the
// next turn. Ending the process instead can leave the session locked for
// seconds, so that is only the fallback.
func (b *backend) closeReplay(s *session, c *acpexec.Client) {
	if b.opts.Agent.Replay == nil {
		return
	}
	b.mu.Lock()
	open := s.replay.open
	s.replay.open, s.activeModel = false, ""
	b.mu.Unlock()
	if !open {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), replayCloseTimeout)
	defer cancel()
	if _, err := c.CloseSession(ctx, acp.CloseSessionRequest{SessionId: acp.SessionId(s.id)}); err != nil {
		slog.Warn("Closing agent session", "platform", b.opts.Agent.ID, "native_session_id", s.id, "error_type", errorType(err))
		_ = c.Close()
	}
}

// closeIdleReplays releases sessions without a turn before their agents stop.
func (b *backend) closeIdleReplays() {
	if b.opts.Agent.Replay == nil {
		return
	}
	var work sync.WaitGroup
	b.mu.Lock()
	for _, s := range b.sessions {
		if c := s.client; c != nil && s.turn == nil && s.replay.open {
			work.Go(func() { b.closeReplay(s, c) })
		}
	}
	b.mu.Unlock()
	work.Wait()
}

// settleReplay reads the finished turn back from the agent, releases the
// session and returns the events that turn the live messages into the stored
// ones, with the resulting view. The prompt of a failed turn stays shown even if
// the agent did not store it. The view leaves it out, because no ingestion will
// ever confirm it.
func (b *backend) settleReplay(c *acpexec.Client, s *session, t *turn, sent, failed bool, reason string) ([]providerprotocol.Event, []messageView) {
	if !sent {
		b.closeReplay(s, c)
		return b.retractedView(s, t), nil
	}
	ctx, cancel := context.WithTimeout(b.ctx, replaySettleTimeout)
	defer cancel()
	replayed, err := b.load(ctx, s, c, []acp.McpServer{})
	b.closeReplay(s, c)
	if err != nil {
		slog.Warn("Reading a finished turn back", "platform", b.opts.Agent.ID, "native_session_id", s.id, "error_type", errorType(err))
		// A replay that is still arriving must not reach the next load.
		_ = c.Close()
	}
	b.mu.Lock()
	live := slices.Clone(s.view)
	b.mu.Unlock()
	if err == nil {
		stored := storedViews(s, replayed, t.first)
		size, shown := 0, 0
		for _, m := range stored {
			size += m.cost(s)
		}
		for _, m := range live {
			shown += m.cost(s)
		}
		b.mu.Lock()
		fits := b.fitsLocked(s, t, size-shown)
		b.mu.Unlock()
		if fits {
			if failed {
				live = slices.DeleteFunc(live, func(m messageView) bool {
					return m.role == "user" && !slices.ContainsFunc(stored, func(n messageView) bool { return n.id == m.id })
				})
			}
			return storedEvents(s, live, stored), stored
		}
	}
	// Keep showing what was streamed. Ingestion replaces it under the same IDs.
	var events []providerprotocol.Event
	for i := range live {
		m := &live[i]
		m.native = err == nil
		if m.role == "assistant" {
			m.completed, m.finish = time.Now().UnixMilli(), reason
			events = append(events, m.message(s))
		}
	}
	return events, live
}

// storedViews returns the replayed messages from index first on, as ingestion
// stores them.
func storedViews(s *session, replayed *acpexec.ReplayConverter, first int) []messageView {
	index := map[string]int{}
	for i := first; i < replayed.Len(); i++ {
		index[acpexec.MessageID(s.id, i)] = -1
	}
	messages, parts, _, _ := replayed.Build()
	var out []messageView
	for _, m := range messages {
		var d db.MessageData
		if _, ok := index[m.ID]; !ok || json.Unmarshal(m.Data, &d) != nil || d.Time == nil {
			continue
		}
		index[m.ID] = len(out)
		out = append(out, messageView{id: m.ID, role: d.Role, created: d.Time.Created, completed: d.Time.Completed,
			finish: d.Finish, native: true, stable: true})
	}
	for _, p := range parts {
		i, ok := index[p.MessageID]
		var data map[string]any
		if !ok || i < 0 || json.Unmarshal(p.Data, &data) != nil {
			continue
		}
		if part := dataPart(s, p.MessageID, p.ID, data); part != nil {
			out[i].parts = append(out[i].parts, part)
		}
	}
	return out
}

// storedEvents replaces live messages with the stored ones that share their IDs.
func storedEvents(s *session, live, stored []messageView) []providerprotocol.Event {
	var events []providerprotocol.Event
	for _, m := range live {
		i := slices.IndexFunc(stored, func(n messageView) bool { return n.id == m.id })
		if i < 0 {
			events = append(events, removals(s, []messageView{m})...)
			continue
		}
		for _, p := range m.parts {
			if p.id != "" && !slices.ContainsFunc(stored[i].parts, func(n *livePart) bool { return n.id == p.id }) {
				events = append(events, event("message.part.removed", map[string]any{"sessionID": s.id, "messageID": m.id, "partID": p.id}))
			}
		}
	}
	for _, m := range stored {
		events = append(events, m.upserts(s)...)
	}
	return events
}

// reconcileReplay releases the head of the retained chain once ingestion stored
// its messages. A turn nobody confirms is let go after retainTimeout, and
// retracted if it could not be read back either.
func (b *backend) reconcileReplay(s *session, turn settledTurn, req providerprotocol.HistoryConfirmation) (bool, error) {
	confirmed := matchesReceipt(turn.view, req)
	if !confirmed && time.Since(turn.settled) < retainTimeout {
		return false, nil
	}
	if !confirmed && !turn.view[0].native {
		slog.Warn("Retracting an unconfirmed turn", "platform", b.opts.Agent.ID, "native_session_id", s.id, "messages", len(turn.view))
		return b.drop(s, turn, nil)
	}
	turn.view = slices.Clone(turn.view)
	turn.view[0].native = true // stored under the same IDs, so nothing is replaced
	return b.release(s, turn, turn.view)
}
