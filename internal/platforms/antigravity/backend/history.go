package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/providerprotocol"
)

type settledTurn struct {
	prefix   string
	baseline map[string]bool
	view     []messageView
}

func (b *backend) historyBaseline(ctx context.Context, s *session) map[string]bool {
	ctx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()
	snapshot, err := b.history.HistorySnapshot(ctx, s.id)
	if err != nil && !s.fresh {
		return nil
	}
	ids := map[string]bool{}
	if snapshot != nil {
		for _, m := range snapshot.Messages {
			ids[m.ID] = true
		}
	}
	return ids
}

func (b *backend) settledView(s *session, t *turn, reason acp.StopReason) ([]providerprotocol.Event, []messageView) {
	b.mu.Lock()
	view := append([]messageView(nil), s.view...)
	b.mu.Unlock()
	if len(view) == 0 {
		return nil, nil
	}
	var events []providerprotocol.Event
	if t.baseline != nil {
		ctx, cancel := context.WithTimeout(b.ctx, time.Second)
		defer cancel()
		for {
			snapshot, err := b.history.HistorySnapshot(ctx, s.id)
			if err == nil {
				if native := matchNative(view, t.baseline, snapshot); native != nil {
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

// Match only the entire appended suffix in order. A repeated prompt or a
// partial native snapshot must not turn old content into a new turn receipt.
func matchNative(live []messageView, baseline map[string]bool, snapshot *db.HistorySnapshot) []messageView {
	if snapshot == nil || len(live) == 0 || baseline == nil {
		return nil
	}
	parts := map[string]string{}
	for _, p := range snapshot.Parts {
		var d struct{ Type, Text string }
		if json.Unmarshal(p.Data, &d) == nil && d.Type == "text" && p.ID == p.MessageID+":text" {
			parts[p.MessageID] = d.Text
		}
	}
	var result []messageView
	for _, m := range snapshot.Messages {
		if baseline[m.ID] {
			continue
		}
		var d db.MessageData
		if json.Unmarshal(m.Data, &d) != nil || len(result) >= len(live) {
			return nil
		}
		old := live[len(result)]
		text, ok := parts[m.ID]
		if !ok || d.Role != old.role || text != old.text || d.Time == nil || (d.Role == "assistant" && d.Time.Completed == 0) {
			return nil
		}
		result = append(result, messageView{id: m.ID, role: d.Role, text: text, model: d.ModelID,
			thought: old.thought, created: d.Time.Created, completed: d.Time.Completed, finish: d.Finish, native: true})
	}
	if len(result) != len(live) {
		return nil
	}
	return result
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

func (b *backend) confirmHistory(ctx context.Context, s *session, req providerprotocol.HistoryConfirmation) error {
	b.mu.Lock()
	// Retain the receipt only while a turn is active, to settle the race
	// between ingestion and ACP returning from session/prompt.
	if s.turn != nil {
		s.receipt = req
	}
	var delayed []settledTurn
	out := s.retained[:0]
	for _, turn := range s.retained {
		if !matchesReceipt(turn.view, req) {
			out = append(out, turn)
			if !turn.view[0].native && turn.baseline != nil {
				delayed = append(delayed, turn)
			}
		}
	}
	clear(s.retained[len(out):])
	s.retained = out
	b.mu.Unlock()
	if len(delayed) == 0 {
		return nil
	}
	snapshot, err := b.history.HistorySnapshot(ctx, s.id)
	if err != nil {
		return nil
	} // ingestion may retry after the native file stops changing
	for _, turn := range delayed {
		native := matchNative(turn.view, turn.baseline, snapshot)
		if native == nil || !matchesReceipt(native, req) {
			continue
		}
		events := make([]providerprotocol.Event, 0, len(turn.view)+len(native)*2)
		for _, m := range turn.view {
			events = append(events, event("message.removed", map[string]any{"sessionID": s.id, "messageID": m.id}))
		}
		for _, m := range native {
			events = append(events, m.upserts(s)...)
		}
		remaining := 0
		_, err := b.sup.PublishIf(func() bool {
			b.mu.Lock()
			defer b.mu.Unlock()
			for _, retained := range s.retained {
				if retained.prefix == turn.prefix {
					return true
				}
			}
			return false
		}, func(providerprotocol.Event) {
			remaining++
			if remaining != len(events) {
				return
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			for i, retained := range s.retained {
				if retained.prefix == turn.prefix {
					s.retained = append(s.retained[:i], s.retained[i+1:]...)
					break
				}
			}
			if s.latest.id == turn.view[len(turn.view)-1].id {
				s.latest = native[len(native)-1]
			}
		}, events...)
		if err != nil {
			return err
		}
	}
	return nil
}
