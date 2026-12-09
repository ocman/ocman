package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// baseline marks where a turn's native messages begin in the append-only
// transcript: directly after the message with ID after, or at its start when
// after is empty. An unknown baseline is not an empty history.
type baseline struct {
	after string
	known bool
}

// settledTurn is a settled turn whose messages ingestion has not yet
// confirmed. Retained turns form a chain in settlement order.
type settledTurn struct {
	prefix   string
	baseline baseline
	view     []messageView
}

// historyBaseline reads where the next turn starts, retrying briefly because
// the native transcript is unreadable while the agent rewrites it.
func (b *backend) historyBaseline(ctx context.Context, s *session) baseline {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for {
		read, stop := context.WithTimeout(ctx, 600*time.Millisecond)
		snapshot, err := b.history.HistorySnapshot(read, s.id)
		stop()
		switch {
		case err == nil && (snapshot == nil || len(snapshot.Messages) == 0):
			return baseline{known: true}
		case err == nil:
			return baseline{after: snapshot.Messages[len(snapshot.Messages)-1].ID, known: true}
		case s.fresh:
			return baseline{known: true}
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return baseline{}
		}
	}
}

func (b *backend) settledView(s *session, t *turn, reason acp.StopReason) ([]providerprotocol.Event, []messageView) {
	b.mu.Lock()
	view := append([]messageView(nil), s.view...)
	pending := b.pendingLocked(s, t, view)
	b.mu.Unlock()
	if len(view) == 0 {
		return nil, nil
	}
	var events []providerprotocol.Event
	if pending[0].baseline.known {
		ctx, cancel := context.WithTimeout(b.ctx, time.Second)
		defer cancel()
		for {
			snapshot, err := b.history.HistorySnapshot(ctx, s.id)
			if err == nil {
				if native := locate(snapshot, pending)[len(pending)-1]; native != nil {
					for _, m := range view {
						events = append(events, event("message.removed", map[string]any{"sessionID": s.id, "messageID": m.id}))
					}
					for _, m := range native {
						events = append(events, m.upserts(s)...)
					}
					return events, native
				}
			}
			timer := time.NewTimer(80 * time.Millisecond)
			select {
			case <-timer.C:
				b.mu.Lock()
				pending = b.pendingLocked(s, t, view)
				b.mu.Unlock()
				continue
			case <-ctx.Done():
				timer.Stop()
			}
			break
		}
	}
	for i := range view {
		m := &view[i]
		if m.role == "assistant" {
			m.completed = time.Now().UnixMilli()
			m.finish = string(reason)
			events = append(events, m.message(s))
		}
	}
	return events, view
}

// pendingLocked returns the retained chain followed by the settling turn.
func (b *backend) pendingLocked(s *session, t *turn, view []messageView) []settledTurn {
	return append(slices.Clone(s.retained), settledTurn{prefix: t.prefix, baseline: t.baseline, view: view})
}

// locate places pending turns, in settlement order, in the append-only native
// transcript. The first turn starts after its baseline, which admission and
// release keep known, and each later turn directly after the previous one.
// Only the first len(view) messages from there are compared, so later turns
// reaching the transcript early cannot strand an earlier one. Matching is
// exact on role, text and completion, so a repeated prompt cannot claim an
// older turn. Unplaced turns get nil.
func locate(snapshot *db.HistorySnapshot, turns []settledTurn) [][]messageView {
	out := make([][]messageView, len(turns))
	if snapshot == nil || len(turns) == 0 || !turns[0].baseline.known {
		return out
	}
	texts := map[string]string{}
	for _, p := range snapshot.Parts {
		var d struct{ Type, Text string }
		if json.Unmarshal(p.Data, &d) == nil && d.Type == "text" && p.ID == p.MessageID+":text" {
			texts[p.MessageID] = d.Text
		}
	}
	cursor := -1
	if turns[0].baseline.after == "" {
		cursor = 0
	}
	native := make([]*messageView, len(snapshot.Messages))
	for i, m := range snapshot.Messages {
		if m.ID == turns[0].baseline.after {
			cursor = i + 1
		}
		var d db.MessageData
		text, ok := texts[m.ID]
		if json.Unmarshal(m.Data, &d) == nil && ok && d.Time != nil {
			native[i] = &messageView{id: m.ID, role: d.Role, text: text, model: d.ModelID, created: d.Time.Created,
				completed: d.Time.Completed, finish: d.Finish, native: true}
		}
	}
	if cursor < 0 {
		return out
	}
	for i, turn := range turns {
		if cursor+len(turn.view) > len(native) {
			return out
		}
		var placed []messageView
		for k, old := range turn.view {
			m := native[cursor+k]
			if m == nil || m.role != old.role || m.text != old.text || (m.role == "assistant" && m.completed == 0) || (old.native && m.id != old.id) {
				return out
			}
			placed = append(placed, *m)
			placed[k].thought = old.thought
		}
		out[i], cursor = placed, cursor+len(turn.view)
	}
	return out
}

func textDigest(text string) string {
	data, _ := json.Marshal(map[string]string{"type": "text", "text": text})
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

// HistoryConfirmation identifies the text and messages durably committed by
// ingestion. It never substitutes a matching prompt with a different native ID.
func HistoryConfirmation(snapshot *db.HistorySnapshot) providerprotocol.HistoryConfirmation {
	r := providerprotocol.HistoryConfirmation{Entries: map[string]string{}}
	if snapshot == nil {
		return r
	}
	for _, m := range snapshot.Messages {
		r.Entries["m:"+m.ID] = "present"
	}
	for _, p := range snapshot.Parts {
		var value struct{ Type, Text string }
		if json.Unmarshal(p.Data, &value) == nil && value.Type == "text" {
			r.Entries["p:"+p.ID] = textDigest(value.Text)
		}
	}
	return r
}

func matchesReceipt(view []messageView, req providerprotocol.HistoryConfirmation) bool {
	for _, m := range view {
		if !m.native || req.Entries["m:"+m.id] != "present" || req.Entries["p:"+m.id+":text"] != textDigest(m.text) {
			return false
		}
	}
	return true
}

// Acknowledgment prunes through the supplied sequence, so an earlier
// unconfirmed turn also blocks acknowledgment of later turns. It does not
// delay idle or admission.
func (b *backend) canAck(s *session) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(s.retained) == 0
}

// confirmHistory releases the longest confirmed prefix of the retained chain.
// Releasing in order keeps every unreleased turn directly after a known one.
func (b *backend) confirmHistory(ctx context.Context, s *session, req providerprotocol.HistoryConfirmation) error {
	b.mu.Lock()
	// Retain the receipt only while a turn is active, to settle the race
	// between ingestion and ACP returning from session/prompt.
	if s.turn != nil {
		s.receipt = req
	}
	b.mu.Unlock()
	// A turn may settle onto the chain while earlier ones are released.
	for {
		b.mu.Lock()
		turns := slices.Clone(s.retained)
		b.mu.Unlock()
		if len(turns) == 0 {
			return nil
		}
		var natives [][]messageView
		for i, turn := range turns {
			native := turn.view
			if len(native) != 0 && !native[0].native {
				if natives == nil {
					snapshot, err := b.history.HistorySnapshot(ctx, s.id)
					if err != nil {
						return nil
					} // ingestion may retry after the native file stops changing
					natives = locate(snapshot, turns)
				}
				native = natives[i]
			}
			if native == nil || !matchesReceipt(native, req) {
				return nil
			}
			if released, err := b.release(s, turn, native); !released || err != nil {
				return err
			}
		}
	}
}

// release replaces the head of the retained chain with its native messages
// and anchors the next turn directly after them.
func (b *backend) release(s *session, turn settledTurn, native []messageView) (bool, error) {
	head := func() bool {
		return len(s.retained) != 0 && s.retained[0].prefix == turn.prefix
	}
	apply := func() {
		s.retained = slices.Delete(s.retained, 0, 1)
		next := baseline{after: native[len(native)-1].id, known: true}
		if len(s.retained) != 0 {
			s.retained[0].baseline = next
		} else if s.turn != nil {
			s.turn.baseline = next
		}
		if s.latest.id == turn.view[len(turn.view)-1].id {
			s.latest = native[len(native)-1]
		}
	}
	var events []providerprotocol.Event
	if !turn.view[0].native {
		for _, m := range turn.view {
			events = append(events, event("message.removed", map[string]any{"sessionID": s.id, "messageID": m.id}))
		}
		for _, m := range native {
			events = append(events, m.upserts(s)...)
		}
	}
	if len(events) == 0 {
		b.mu.Lock()
		defer b.mu.Unlock()
		if !head() {
			return false, nil
		}
		apply()
		return true, nil
	}
	remaining := 0
	return b.sup.PublishIf(func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return head()
	}, func(providerprotocol.Event) {
		remaining++
		if remaining != len(events) {
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		apply()
	}, events...)
}
