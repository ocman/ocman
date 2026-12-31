package acpbackend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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
	open bool // the session is open in session.client
	// unsaved marks a session that ends with its client, see Replay.Unsaved.
	unsaved bool
	loader  *acpexec.ReplayConverter
	// receipt is the last one that arrived while turns awaited ingestion. A
	// release without a receipt needs it to tell what ingestion stored.
	receipt providerprotocol.HistoryConfirmation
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
	r := b.opts.Agent.Replay
	b.mu.Lock()
	unsaved := s.replay.unsaved && s.replay.open
	b.mu.Unlock()
	if unsaved { // still open, and nothing is stored
		return b.settleRetained(s, 0)
	}
	var replayed *acpexec.ReplayConverter
	var err error
	if r.Check != nil {
		err = r.Check(b.opts.Root, s.id)
	}
	if err == nil {
		replayed, err = b.load(ctx, s, c, nil)
	}
	if err == nil && r.Read != nil {
		var stored Stored
		stored, err = r.Read(ctx, b.opts.Root, s.id)
		replayed, t.failure = stored.ReplayConverter, stored.FailureID
	}
	if err == nil { // send repeats this, but by then the turn can have begun
		err = b.recheck(s, c)
	}
	if err == nil {
		if err := b.settleRetained(s, replayed.Len()); err != nil {
			b.closeReplay(s, c)
			return err
		}
		t.first = replayed.Len()
		if s.unclaimed {
			s.created = startedAt(replayed)
		}
		return nil
	}
	if busy := b.busyError(err); !errors.Is(busy, err) {
		b.closeReplay(s, c)
		return busy
	}
	// A replay that is still arriving must not reach the next load.
	b.closeReplay(s, c)
	_ = c.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, acpexec.ErrSessionNotListed) || (r.Missing != nil && r.Missing(err)) {
		return refused("this session no longer exists in " + b.opts.Agent.Name)
	}
	if signIn := b.signInError(err); signIn != nil {
		return signIn
	}
	// Only the code: the agent's text is not meant for the user.
	reason := ""
	if rpc := (*acp.RequestError)(nil); errors.As(err, &rpc) {
		reason = fmt.Sprintf(" (error %d)", rpc.Code)
	}
	slog.Warn("Opening agent session", "platform", b.opts.Agent.ID, "native_session_id", s.id, "error_type", errorType(err))
	return refused(fmt.Sprintf("%s could not open this session%s", b.opts.Agent.Name, reason))
}

// recheck refuses s if another program opened it since c did. Nothing else can
// open an unsaved session.
func (b *backend) recheck(s *session, c *acpexec.Client) error {
	b.mu.Lock()
	unsaved := s.replay.unsaved
	b.mu.Unlock()
	if r := b.opts.Agent.Replay; r != nil && r.Recheck != nil && !unsaved {
		return r.Recheck(b.opts.Root, s.id, c.PID())
	}
	return nil
}

// settleRetained makes up for retained turns that could not be read back, now
// that a load showed that the agent stored count messages. It retracts what the
// agent did not store, because the next turn gets the same IDs. The rest waits
// for ingestion like any turn that was read back.
func (b *backend) settleRetained(s *session, count int) error {
	stored := make(map[string]bool, count)
	for i := range count {
		stored[acpexec.MessageID(s.id, i)] = true
	}
	var missing []messageView
	b.mu.Lock()
	for _, turn := range s.retained {
		if !turn.view[0].native {
			_, lost := splitStored(turn.view, stored)
			missing = append(missing, lost...)
		}
	}
	b.mu.Unlock()
	settle := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		var turns []settledTurn
		for _, turn := range s.retained {
			if !turn.view[0].native {
				kept, _ := splitStored(turn.view, stored)
				if len(kept) == 0 {
					continue
				}
				kept[0].native = true
				turn.view, turn.settled = kept, time.Now()
			}
			turns = append(turns, turn)
		}
		s.retained, s.replay.receipt = turns, providerprotocol.HistoryConfirmation{}
		s.cost.turn = nil // recount
		if slices.ContainsFunc(missing, func(m messageView) bool { return m.id == s.latest.id }) {
			s.latest = messageView{}
			if n := len(turns); n != 0 {
				s.latest = turns[n-1].view[len(turns[n-1].view)-1]
			}
		}
	}
	events := removals(s, missing)
	if len(events) == 0 {
		settle()
		return nil
	}
	published := 0
	_, err := b.sup.PublishIf(nil, func(providerprotocol.Event) {
		if published++; published == len(events) {
			settle()
		}
	}, events...)
	return err
}

// splitStored separates the messages of view whose IDs are in stored.
func splitStored(view []messageView, stored map[string]bool) (kept, missing []messageView) {
	for _, m := range view {
		if stored[m.id] {
			kept = append(kept, m)
		} else {
			missing = append(missing, m)
		}
	}
	return kept, missing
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
	if b.opts.Agent.Replay.ListedOnly {
		if _, err := c.ListedSession(ctx, acp.SessionId(s.id), s.dir); err != nil {
			return nil, err
		}
	}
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
	if end := b.opts.Agent.Replay.End; end != nil && end(p) {
		s.replay.loader.End()
	}
	s.replay.loader.Apply(p.Update)
	return true
}

// closeReplay releases s, so another process can open it, and keeps c for the
// next turn. Ending the process instead can leave the session locked for
// seconds, so that is only the fallback. An unsaved session stays open.
func (b *backend) closeReplay(s *session, c *acpexec.Client) {
	if b.opts.Agent.Replay == nil {
		return
	}
	b.mu.Lock()
	if s.replay.unsaved {
		b.mu.Unlock()
		return
	}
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
// ever confirm it. failure is Stored.Failure.
func (b *backend) settleReplay(c *acpexec.Client, s *session, t *turn, sent, failed bool, reason string) (events []providerprotocol.Event, view []messageView, failure string) {
	if !sent {
		b.closeReplay(s, c)
		return b.retractedView(s, t), nil, ""
	}
	replayed, err := b.readBack(s, c)
	if err != nil {
		slog.Warn("Reading a finished turn back", "platform", b.opts.Agent.ID, "native_session_id", s.id, "error_type", errorType(err))
		// A replay that is still arriving must not reach the next load.
		_ = c.Close()
	}
	if replayed.FailureID != "" && replayed.FailureID == t.failure {
		replayed.Failure = "" // an earlier turn's
	}
	b.mu.Lock()
	live := slices.Clone(s.view)
	b.mu.Unlock()
	if err == nil {
		stored := storedViews(s, replayed.ReplayConverter, t.first)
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
			return storedEvents(s, live, stored), stored, replayed.Failure
		}
	}
	// Keep showing what was streamed. Ingestion replaces it under the same IDs.
	for i := range live {
		m := &live[i]
		m.native = err == nil
		if m.role == "assistant" {
			m.completed, m.finish = time.Now().UnixMilli(), reason
			events = append(events, m.message(s))
		}
	}
	return events, live, replayed.Failure
}

// readBack releases the session after a turn and returns what the agent stored.
func (b *backend) readBack(s *session, c *acpexec.Client) (Stored, error) {
	r := b.opts.Agent.Replay
	ctx, cancel := context.WithTimeout(b.ctx, replaySettleTimeout)
	defer cancel()
	if r.Read == nil {
		replayed, err := b.load(ctx, s, c, []acp.McpServer{})
		b.closeReplay(s, c)
		return Stored{ReplayConverter: replayed}, err
	}
	b.mu.Lock()
	unsaved := s.replay.unsaved
	b.mu.Unlock()
	if unsaved {
		// A prompt that the agent answered itself, such as a command, can
		// leave the session without a record.
		if _, err := r.Read(ctx, b.opts.Root, s.id); errors.Is(err, fs.ErrNotExist) {
			return Stored{ReplayConverter: acpexec.NewReplayConverter(s.id, time.Now().UnixMilli())}, nil
		}
		b.mu.Lock()
		s.replay.unsaved = false
		b.mu.Unlock()
	}
	b.closeReplay(s, c) // first, so the record is complete
	return r.Read(ctx, b.opts.Root, s.id)
}

// lastText is the text that ends the live view, or empty.
func (b *backend) lastText(s *session) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n := len(s.view); n != 0 && s.view[n-1].role == "assistant" {
		if parts := s.view[n-1].parts; len(parts) != 0 && parts[len(parts)-1].kind == "text" {
			return parts[len(parts)-1].text
		}
	}
	return ""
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
// its messages. A turn nobody confirms is let go after retainTimeout. If it
// could not be read back either, the messages that ingestion lacks are
// retracted. No later turn uses their IDs: settleRetained runs before it starts.
func (b *backend) reconcileReplay(s *session, turn settledTurn) (bool, error) {
	b.mu.Lock()
	receipt := s.replay.receipt
	b.mu.Unlock()
	confirmed := matchesReceipt(turn.view, receipt)
	if !confirmed && time.Since(turn.settled) < retainTimeout {
		return false, nil
	}
	if !confirmed && !turn.view[0].native {
		stored := map[string]bool{}
		for _, m := range turn.view {
			stored[m.id] = receipt.Entries["m:"+m.id] == "present"
		}
		kept, missing := splitStored(turn.view, stored)
		slog.Warn("Retracting unconfirmed messages", "platform", b.opts.Agent.ID, "native_session_id", s.id, "messages", len(missing))
		var latest messageView
		if len(kept) != 0 {
			latest = kept[len(kept)-1]
		}
		turn.view = missing
		return b.popHead(s, turn, nil, turn.baseline, latest)
	}
	turn.view = slices.Clone(turn.view)
	turn.view[0].native = true // stored under the same IDs, so nothing is replaced
	return b.release(s, turn, turn.view)
}
