package acpbackend

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// replacedView is a live message whose content native history now holds.
type replacedView struct {
	index    int
	live     messageView
	nativeID string
}

// confirmActive removes the temporary IDs of the active turn's messages as
// soon as ingestion confirms them, since the agent writes individual steps
// before session/prompt returns. Messages with text stay in the view, covered,
// because settlement needs them to match the turn. Messages with only
// reasoning cannot be matched there and leave the view.
func (b *backend) confirmActive(ctx context.Context, s *session, receipt providerprotocol.HistoryConfirmation) error {
	b.mu.Lock()
	t := s.turn
	if b.opts.Agent.Replay != nil || t == nil || len(s.view) == 0 || s.view[len(s.view)-1].covered || len(receipt.Entries) == 0 {
		b.mu.Unlock()
		return nil
	}
	view := slices.Clone(s.view)
	reasoned := t.reasoned
	chain := b.pendingLocked(s, t, view[:1], false)
	b.mu.Unlock()

	snapshot, err := b.history.HistorySnapshot(ctx, s.id)
	if err != nil {
		if ctx.Err() == nil {
			b.confirmLater(s, t, b.timings.confirmRetry)
		}
		return ctx.Err()
	}
	prompt := locate(snapshot, chain)[len(chain)-1]
	if len(prompt) == 0 {
		return nil
	}
	replaced := replacedViews(snapshot, view, prompt[0].id, reasoned, receipt)
	if len(replaced) == 0 {
		return nil
	}
	var events []providerprotocol.Event
	for _, r := range replaced {
		events = append(events, event("message.removed", map[string]any{
			"sessionID": s.id, "messageID": r.live.id, "replacementID": r.nativeID,
		}))
	}
	t.content.Lock()
	defer t.content.Unlock()
	select {
	case <-t.returned:
		return nil
	default:
	}
	n := 0
	_, err = b.sup.PublishIf(func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return s.turn == t && !slices.ContainsFunc(replaced, func(r replacedView) bool {
			if r.index >= len(s.view) {
				return true
			}
			m := s.view[r.index]
			return m.id != r.live.id || m.covered || m.text != r.live.text || m.thought != r.live.thought
		})
	}, func(providerprotocol.Event) {
		b.mu.Lock()
		defer b.mu.Unlock()
		r := replaced[n]
		n++
		i := slices.IndexFunc(s.view, func(m messageView) bool { return m.id == r.live.id })
		if r.live.text != "" {
			s.view[i].covered = true
			return
		}
		s.view = slices.Delete(s.view, i, i+1)
		s.cost.turn = nil // recount without the removed message
		t.reasoned = r.nativeID
	}, events...)
	return err
}

// replacedViews matches a turn's live messages, in order, against the native
// messages from its prompt on, stopping at the first one not stored yet.
// Reasoning is only matched after the message reasoned, whose own reasoning
// already replaced an earlier live message.
func replacedViews(snapshot *db.HistorySnapshot, view []messageView, prompt, reasoned string, receipt providerprotocol.HistoryConfirmation) []replacedView {
	native := nativeViews(snapshot)
	thoughts := nativeThoughts(snapshot)
	position := func(id string) int {
		return slices.IndexFunc(snapshot.Messages, func(m db.Message) bool { return m.ID == id })
	}
	cursor, afterReasoned := position(prompt), position(reasoned)+1
	var out []replacedView
	for i, m := range view {
		if m.text == "" {
			start := max(cursor, afterReasoned)
			id, used := placeThought(snapshot.Messages[start:], native[start:], thoughts, m.thought)
			if used == 0 || receipt.Entries["m:"+id] != "present" {
				break
			}
			cursor = start + used
			out = append(out, replacedView{index: i, live: m, nativeID: id})
			continue
		}
		placed, used := place(native[cursor:], settledTurn{view: view[i : i+1]})
		if placed == nil || !matchesReceipt(placed, receipt) {
			break
		}
		cursor += used
		if !m.covered {
			out = append(out, replacedView{index: i, live: m, nativeID: placed[0].id})
		}
	}
	return out
}

// placeThought matches live reasoning, which can span several native steps,
// against the reasoning of the messages it starts with. It returns the last
// message matched and how many were consumed, or 0 unless all of it matched.
// Messages with text end the search: they replace a live message with text.
func placeThought(messages []db.Message, native []*messageView, thoughts map[string]string, live string) (string, int) {
	rest := strings.TrimSpace(live)
	if rest == "" {
		return "", 0
	}
	for i, m := range messages {
		if native[i] != nil {
			return "", 0
		}
		thought := thoughts[m.ID]
		if thought == "" {
			continue
		}
		after, ok := strings.CutPrefix(rest, thought)
		if !ok {
			return "", 0
		}
		if rest = strings.TrimSpace(after); rest == "" {
			return m.ID, i + 1
		}
	}
	return "", 0
}

// nativeThoughts maps completed native messages to their trimmed reasoning.
func nativeThoughts(snapshot *db.HistorySnapshot) map[string]string {
	completed := map[string]bool{}
	for _, m := range snapshot.Messages {
		var d db.MessageData
		completed[m.ID] = json.Unmarshal(m.Data, &d) == nil && d.Time != nil && d.Time.Completed != 0
	}
	thoughts := map[string]string{}
	for _, p := range snapshot.Parts {
		var d struct{ Type, Text string }
		if completed[p.MessageID] && json.Unmarshal(p.Data, &d) == nil && d.Type == "reasoning" {
			thoughts[p.MessageID] = strings.TrimSpace(d.Text)
		}
	}
	return thoughts
}

// confirmLater checks the active turn against its latest receipt again once
// delay passes without another call. Ingestion can commit a step before its
// last chunk arrives, and sends no other receipt until the transcript changes.
func (b *backend) confirmLater(s *session, t *turn, delay time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s.turn != t || len(s.receipt.Entries) == 0 {
		return
	}
	if t.recheck != nil {
		t.recheck.Reset(delay)
		return
	}
	t.recheck = time.AfterFunc(delay, func() {
		if !b.enter() {
			return
		}
		defer b.work.Done()
		b.mu.Lock()
		receipt, active := s.receipt, s.turn == t
		b.mu.Unlock()
		if !active {
			return
		}
		if err := b.confirmActive(t.ctx, s, receipt); err != nil && t.ctx.Err() == nil {
			slog.Warn("Replacing live agent messages", "platform", b.opts.Agent.ID, "native_session_id", s.id, "error", err)
		}
	})
}
