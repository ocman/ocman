package acpbackend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// historyTimings bounds how long a turn waits on native history.
type historyTimings struct {
	baseline      time.Duration // total wait for a readable transcript at admission
	baselineRead  time.Duration // one transcript read at admission
	baselineRetry time.Duration
	settle        time.Duration // wait for native history when a turn settles
	settleRetry   time.Duration
	confirmQuiet  time.Duration // pause in streaming before checking an earlier receipt again
	confirmRetry  time.Duration // same, after native history was unreadable
}

var defaultHistoryTimings = historyTimings{
	baseline: 2 * time.Second, baselineRead: 600 * time.Millisecond, baselineRetry: 100 * time.Millisecond,
	settle: time.Second, settleRetry: 80 * time.Millisecond,
	confirmQuiet: 250 * time.Millisecond, confirmRetry: time.Second,
}

const (
	// retainTimeout bounds how long an unconfirmed turn holds acknowledgment.
	// Past it, the turn is released if native history holds it, and its live
	// messages are retracted otherwise.
	retainTimeout = 2 * time.Minute
	// unreadableGrace is how long past retainTimeout an expired turn waits
	// for unreadable native history before its live messages are retracted.
	unreadableGrace = retainTimeout
)

// baseline marks where a turn's native messages begin in the append-only
// transcript: directly after the message with ID after, or at its start when
// after is empty. When turns before it were dropped, which may or may not
// have reached the transcript, the turn may instead start up to skip messages
// later. An unknown baseline is not an empty history.
type baseline struct {
	after string
	known bool
	skip  int
}

// settledTurn is a settled turn whose messages ingestion has not yet
// confirmed. Retained turns form a chain in settlement order. An unfinished
// turn was interrupted or failed, so its final native answer may be incomplete.
type settledTurn struct {
	prefix     string
	baseline   baseline
	view       []messageView
	unfinished bool
	settled    time.Time
}

// historyBaseline reads where the next turn starts, retrying briefly because
// the native transcript is unreadable while the agent rewrites it.
func (b *backend) historyBaseline(ctx context.Context, s *session) baseline {
	if s.fresh {
		return baseline{known: true}
	}
	ctx, cancel := context.WithTimeout(ctx, b.timings.baseline)
	defer cancel()
	for {
		read, stop := context.WithTimeout(ctx, b.timings.baselineRead)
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
		timer := time.NewTimer(b.timings.baselineRetry)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return baseline{}
		}
	}
}

func (b *backend) settledView(s *session, t *turn, reason acp.StopReason, unfinished bool) ([]providerprotocol.Event, []messageView) {
	b.mu.Lock()
	view := append([]messageView(nil), s.view...)
	pending := b.pendingLocked(s, t, view, unfinished)
	b.mu.Unlock()
	if len(view) == 0 {
		return nil, nil
	}
	var events []providerprotocol.Event
	if pending[0].baseline.known {
		ctx, cancel := context.WithTimeout(b.ctx, b.timings.settle)
		defer cancel()
		for {
			snapshot, err := b.history.HistorySnapshot(ctx, s.id)
			if err == nil {
				if native := locate(snapshot, pending)[len(pending)-1]; native != nil {
					events = removals(s, view)
					for _, m := range native {
						events = append(events, m.upserts(s)...)
					}
					return events, native
				}
			}
			timer := time.NewTimer(b.timings.settleRetry)
			select {
			case <-timer.C:
				b.mu.Lock()
				pending = b.pendingLocked(s, t, view, unfinished)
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
		if m.role == "assistant" && !m.covered {
			m.completed = time.Now().UnixMilli()
			m.finish = string(reason)
			events = append(events, m.message(s))
		}
	}
	return events, view
}

// pendingLocked returns the retained chain followed by the settling turn.
func (b *backend) pendingLocked(s *session, t *turn, view []messageView, unfinished bool) []settledTurn {
	return append(slices.Clone(s.retained), settledTurn{prefix: t.prefix, baseline: t.baseline, view: view, unfinished: unfinished})
}

// locate places pending turns, in settlement order, in the append-only native
// transcript. The first turn starts after its baseline, which admission and
// release keep known, and each later turn directly after the previous one.
// Only the first len(view) messages from there are compared, so later turns
// reaching the transcript early cannot strand an earlier one. Matching is
// exact on role, text and completion, so a repeated prompt cannot claim an
// older turn. The first turn may start up to its baseline's skip later.
// Unplaced turns get nil.
func locate(snapshot *db.HistorySnapshot, turns []settledTurn) [][]messageView {
	out := make([][]messageView, len(turns))
	if snapshot == nil || len(turns) == 0 || !turns[0].baseline.known {
		return out
	}
	native := nativeViews(snapshot)
	cursor := -1
	if turns[0].baseline.after == "" {
		cursor = 0
	}
	for i, m := range snapshot.Messages {
		if m.ID == turns[0].baseline.after {
			cursor = i + 1
		}
	}
	if cursor < 0 {
		return out
	}
	for i, turn := range turns {
		placed, consumed := place(native[cursor:], turn)
		for skip := turns[0].baseline.skip; i == 0 && placed == nil && skip > 0 && cursor < len(native); skip-- {
			// Advance past one comparable text message so non-text steps do not
			// exhaust the re-anchor budget computed from len(turn.view).
			for cursor < len(native) && native[cursor] == nil {
				cursor++
			}
			if cursor >= len(native) {
				break
			}
			cursor++
			placed, consumed = place(native[cursor:], turn)
		}
		if placed == nil {
			return out
		}
		out[i], cursor = placed, cursor+consumed
	}
	return out
}

// place matches turn against the start of native, returning nil on mismatch.
// Non-text native steps (such as tool-only or thinking-only assistant steps)
// before or between matched messages are skipped. Every native answer must be
// complete, except the final one of an unfinished turn: interrupting or failing
// a turn stops only its last step.
func place(native []*messageView, turn settledTurn) ([]messageView, int) {
	placed := make([]messageView, len(turn.view))
	j := 0
	for k, old := range turn.view {
		for j < len(native) && native[j] == nil {
			j++
		}
		if j >= len(native) {
			return nil, 0
		}
		m := native[j]
		j++
		stopped := turn.unfinished && k == len(turn.view)-1
		if m.role != old.role || m.text != old.text || (old.native && m.id != old.id) ||
			(len(old.images) != 0 && !slices.Equal(m.images, old.images)) ||
			(m.role == "assistant" && m.completed == 0 && !stopped) {
			return nil, 0
		}
		placed[k] = *m
		placed[k].thought = old.thought
	}
	return placed, j
}

// nativeViews indexes the snapshot's text and image messages in transcript
// order, with nil for messages that carry no comparable content.
func nativeViews(snapshot *db.HistorySnapshot) []*messageView {
	texts := map[string]string{}
	imagesByMsg := map[string][]liveImage{}
	for _, p := range snapshot.Parts {
		var d struct{ Type, Text, Mime, URL string }
		if json.Unmarshal(p.Data, &d) != nil {
			continue
		}
		if d.Type == "text" && p.ID == p.MessageID+":text" {
			texts[p.MessageID] = d.Text
		} else if d.Type == "file" {
			if suffix, ok := strings.CutPrefix(p.ID, p.MessageID+":image:"); ok {
				if idx, err := strconv.Atoi(suffix); err == nil && idx >= 0 {
					imagesByMsg[p.MessageID] = append(imagesByMsg[p.MessageID], liveImage{
						index: idx, img: platforms.ImageAttachment{Mime: d.Mime, URL: d.URL},
					})
				}
			}
		}
	}
	native := make([]*messageView, len(snapshot.Messages))
	for i, m := range snapshot.Messages {
		var d db.MessageData
		text, hasText := texts[m.ID]
		rawImages := imagesByMsg[m.ID]
		if json.Unmarshal(m.Data, &d) == nil && (hasText || len(rawImages) != 0) && d.Time != nil {
			var imgs []liveImage
			if len(rawImages) != 0 {
				slices.SortFunc(rawImages, func(a, b liveImage) int { return a.index - b.index })
				for _, entry := range rawImages {
					if len(entry.img.URL) <= maxLiveImageBytes {
						imgs = append(imgs, entry)
					}
				}
			}
			native[i] = &messageView{id: m.ID, role: d.Role, text: text, images: imgs, model: d.ModelID, created: d.Time.Created,
				completed: d.Time.Completed, finish: d.Finish, native: true}
		}
	}
	return native
}

func textDigest(text string) string {
	data, _ := json.Marshal(map[string]string{"type": "text", "text": text})
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func fileDigest(mime, url string) string {
	data, _ := json.Marshal(map[string]string{"type": "file", "mime": mime, "url": url})
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

// HistoryConfirmation identifies the text, images and messages durably committed
// by ingestion. It never substitutes a matching prompt with a different native ID.
func HistoryConfirmation(snapshot *db.HistorySnapshot) providerprotocol.HistoryConfirmation {
	r := providerprotocol.HistoryConfirmation{Entries: map[string]string{}}
	if snapshot == nil {
		return r
	}
	for _, m := range snapshot.Messages {
		r.Entries["m:"+m.ID] = "present"
	}
	for _, p := range snapshot.Parts {
		var value struct{ Type, Text, Mime, URL string }
		if json.Unmarshal(p.Data, &value) != nil {
			continue
		}
		switch value.Type {
		case "text":
			r.Entries["p:"+p.ID] = textDigest(value.Text)
		case "file":
			r.Entries["p:"+p.ID] = fileDigest(value.Mime, value.URL)
		}
	}
	return r
}

func matchesReceipt(view []messageView, req providerprotocol.HistoryConfirmation) bool {
	for _, m := range view {
		if m.stable {
			if req.Entries["m:"+m.id] != "present" {
				return false
			}
			continue
		}
		if !m.native || req.Entries["m:"+m.id] != "present" {
			return false
		}
		if m.text != "" && req.Entries["p:"+m.id+":text"] != textDigest(m.text) {
			return false
		}
		for _, item := range m.images {
			if req.Entries[fmt.Sprintf("p:%s:image:%d", m.id, item.index)] != fileDigest(item.img.Mime, item.img.URL) {
				return false
			}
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

// confirmHistory records an ingestion receipt and reconciles the retained
// chain with it.
func (b *backend) confirmHistory(ctx context.Context, s *session, req providerprotocol.HistoryConfirmation) error {
	b.mu.Lock()
	// Retain the receipt only while a turn is active, to settle the race
	// between ingestion and ACP returning from session/prompt.
	if s.turn != nil {
		s.receipt = req
	}
	if b.opts.Agent.Replay != nil && (s.turn != nil || len(s.retained) != 0) {
		s.replay.receipt = req
	}
	b.mu.Unlock()
	if err := b.reconcile(ctx, s, req); err != nil {
		return err
	}
	return b.confirmActive(ctx, s, req)
}

// reconcile releases the longest confirmed prefix of the retained chain.
// Releasing in order keeps every unreleased turn directly after a known one.
// A head retained past retainTimeout no longer waits for the receipt: it is
// released if native history holds it and dropped otherwise. While native
// history stays unreadable, it is dropped once unreadableGrace also passed.
func (b *backend) reconcile(ctx context.Context, s *session, req providerprotocol.HistoryConfirmation) error {
	// A turn may settle onto the chain while earlier ones are released.
	for {
		b.mu.Lock()
		turns := slices.Clone(s.retained)
		b.mu.Unlock()
		if len(turns) == 0 {
			return nil
		}
		var snapshot *db.HistorySnapshot
		var natives [][]messageView
		for i, turn := range turns {
			if turn.view[0].stable {
				if released, err := b.reconcileReplay(s, turn); !released || err != nil {
					return err
				}
				continue
			}
			native := turn.view
			if !native[0].native {
				if natives == nil {
					var err error
					if snapshot, err = b.history.HistorySnapshot(ctx, s.id); err != nil {
						// Ingestion may retry after the native file stops changing.
						if ctx.Err() != nil || time.Since(turn.settled) < retainTimeout+unreadableGrace {
							return nil
						}
						slog.Warn("Retracting agent turn while native history is unreadable", "platform", b.opts.Agent.ID, "native_session_id", s.id, "error", err)
						if dropped, err := b.drop(s, turn, nil); !dropped || err != nil {
							return err
						}
						break
					}
					natives = locate(snapshot, turns)
				}
				native = natives[i]
			}
			expired := time.Since(turn.settled) >= retainTimeout
			if !expired && (native == nil || !matchesReceipt(native, req)) {
				return nil
			}
			if native == nil {
				slog.Warn("Retracting agent turn missing from native history", "platform", b.opts.Agent.ID, "native_session_id", s.id, "messages", len(turn.view))
				// Dropping re-anchors the rest of the chain, so locate again.
				if dropped, err := b.drop(s, turn, snapshot); !dropped || err != nil {
					return err
				}
				break
			}
			if released, err := b.release(s, turn, native); !released || err != nil {
				return err
			}
			if i+1 < len(turns) {
				turns[i+1].baseline = baseline{after: native[len(native)-1].id, known: true}
			}
		}
	}
}

// release replaces the head of the retained chain with its native messages
// and anchors the next turn directly after them.
func (b *backend) release(s *session, turn settledTurn, native []messageView) (bool, error) {
	last := native[len(native)-1]
	return b.popHead(s, turn, native, baseline{after: last.id, known: true}, last)
}

// drop retracts the live messages of a head turn that native history never
// placed, or that could not be read. It removes no native message, because live
// IDs differ from native ones; stable IDs don't, see reconcileReplay. The next
// turn starts somewhere after the dropped turn's baseline, since the agent may
// still have recorded part of the dropped turn.
func (b *backend) drop(s *session, turn settledTurn, snapshot *db.HistorySnapshot) (bool, error) {
	next := turn.baseline
	next.skip += len(turn.view)
	var latest messageView
	if snapshot != nil {
		for _, m := range nativeViews(snapshot) {
			if m != nil {
				latest = *m
			}
		}
	}
	return b.popHead(s, turn, nil, next, latest)
}

// popHead removes turn from the head of the retained chain, replacing its live
// messages with native ones, and hands next to the turn that follows it.
func (b *backend) popHead(s *session, turn settledTurn, native []messageView, next baseline, latest messageView) (bool, error) {
	head := func() bool {
		// settled changes when settleRetained replaced the view meanwhile.
		return len(s.retained) != 0 && s.retained[0].prefix == turn.prefix && s.retained[0].settled.Equal(turn.settled)
	}
	apply := func() {
		s.retained = slices.Delete(s.retained, 0, 1)
		s.cost.turn = nil // recount without the removed turn
		if len(s.retained) != 0 {
			s.retained[0].baseline = next
		} else if s.turn != nil {
			s.turn.baseline = next
		}
		if s.latest.id == turn.view[len(turn.view)-1].id {
			s.latest = latest
		}
	}
	var events []providerprotocol.Event
	if !turn.view[0].native {
		events = removals(s, turn.view)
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
