package acpbackend

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
)

// addThought appends a completed native step holding only reasoning and a tool
// call, as agy records a step that answers with a tool.
func addThought(snapshot *db.HistorySnapshot, n int, thought string) string {
	id := fmt.Sprintf("%s:step:%d", fakeID, n)
	snapshot.Messages = append(snapshot.Messages, db.Message{ID: id, SessionID: fakeID, TimeCreated: int64(n),
		Data: json.RawMessage(fmt.Sprintf(`{"role":"assistant","time":{"created":%d,"completed":%d},"finish":"stop"}`, n, n))})
	reasoning, _ := json.Marshal(map[string]string{"type": "reasoning", "text": thought})
	snapshot.Parts = append(snapshot.Parts,
		db.Part{ID: id + ":reasoning", MessageID: id, SessionID: fakeID, Data: reasoning},
		db.Part{ID: id + ":tool:0", MessageID: id, SessionID: fakeID, Data: json.RawMessage(`{"type":"tool","tool":"bash"}`)})
	return id
}

func activeTurn(t *testing.T) (*backend, *session, *historyResult) {
	t.Helper()
	b, s := testInteractionTurn(t)
	s.turn.prefix, s.turn.baseline = "agy-live", baseline{known: true}
	history := &historyResult{}
	b.history = history
	if err := b.publishUser(s, s.turn, "p"); err != nil {
		t.Fatal(err)
	}
	return b, s, history
}

func stream(t *testing.T, b *backend, s *session, kind, text string) {
	t.Helper()
	if err := b.chunk(s, s.turn, kind, text, nil); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, b *backend, s *session, history *historyResult, native *db.HistorySnapshot) {
	t.Helper()
	// Rechecks read the stored snapshot while the test extends its own.
	history.snapshot.Store(&db.HistorySnapshot{Messages: slices.Clone(native.Messages), Parts: slices.Clone(native.Parts), Partial: true})
	if err := b.confirmHistory(t.Context(), s, HistoryConfirmation(native)); err != nil {
		t.Fatal(err)
	}
}

// liveMessages lists the temporary messages a viewer would see next to history.
func liveMessages(t *testing.T, b *backend) []string {
	t.Helper()
	events, err := b.snapshot(t.Context(), fakeID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, ev := range events {
		if ev.Type != "message.updated" {
			continue
		}
		var p struct{ Info struct{ ID string } }
		if err := json.Unmarshal(ev.Properties, &p); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.Info.ID)
	}
	return ids
}

func replacements(t *testing.T, b *backend) []string {
	t.Helper()
	var ids []string
	for _, ev := range replay(t, b) {
		if ev.Type != "message.removed" {
			continue
		}
		var p struct{ ReplacementID string }
		if err := json.Unmarshal(ev.Properties, &p); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, p.ReplacementID)
	}
	return ids
}

// A step that only thinks and calls tools never streams text, so its live
// reasoning must be replaced by the stored step's reasoning.
func TestCommittedReasoningReplacesLiveReasoning(t *testing.T) {
	b, s, history := activeTurn(t)
	native := nativeTranscript("p")
	stream(t, b, s, "reasoning", "same thought\n\n")
	stream(t, b, s, "reasoning", "next thought\n\n")
	addThought(native, 2, "same thought")
	commit(t, b, s, history, native)
	if got := liveMessages(t, b); len(got) != 1 {
		t.Fatalf("reasoning not stored yet must stay live, got %v", got)
	}
	last := addThought(native, 3, "next thought")
	commit(t, b, s, history, native)
	if got := liveMessages(t, b); len(got) != 0 {
		t.Fatalf("live reasoning shown next to history: %v", got)
	}
	// Repeated reasoning belongs to a new step, not to the stored one.
	stream(t, b, s, "reasoning", "next thought\n\n")
	commit(t, b, s, history, native)
	if got := liveMessages(t, b); len(got) != 1 {
		t.Fatalf("new reasoning claimed an older step: %v", got)
	}
	repeated := addThought(native, 4, "next thought")
	commit(t, b, s, history, native)
	if got, want := replacements(t, b), []string{native.Messages[0].ID, last, repeated}; !slices.Equal(got, want) {
		t.Fatalf("replacements = %v, want %v", got, want)
	}
	// Settlement still matches the turn once its text arrives.
	stream(t, b, s, "text", "answer")
	answer := nativeTranscript("p", "answer")
	answer.Messages[1].ID, answer.Parts[1].ID, answer.Parts[1].MessageID = fakeID+":step:5", fakeID+":step:5:text", fakeID+":step:5"
	native.Messages, native.Parts = append(native.Messages, answer.Messages[1]), append(native.Parts, answer.Parts[1])
	history.snapshot.Store(native)
	if _, view := b.settledView(s, s.turn, "end_turn", false); len(view) != 2 || !view[1].native || view[1].id != fakeID+":step:5" {
		t.Fatalf("turn did not settle on native history: %+v", view)
	}
}

// Ingestion can commit a step before its last chunk arrives. Nothing else may
// change the transcript for minutes, so no later receipt can be relied on.
func TestChunkAfterReceiptIsReplaced(t *testing.T) {
	b, s, history := activeTurn(t)
	stream(t, b, s, "text", "first ")
	commit(t, b, s, history, nativeTranscript("p", "first second"))
	if got := liveMessages(t, b); len(got) != 1 {
		t.Fatalf("a partial answer must stay live, got %v", got)
	}
	stream(t, b, s, "text", "second")
	waitReplaced(t, b)
}

// The transcript can be unreadable just when its receipt arrives.
func TestReceiptIsRetriedWhenHistoryIsUnreadable(t *testing.T) {
	b, s, _ := activeTurn(t)
	stream(t, b, s, "text", "answer")
	native := nativeTranscript("p", "answer")
	history := &flakyHistory{}
	history.snapshot.Store(native)
	history.failures.Store(2)
	b.history = history
	if err := b.confirmHistory(t.Context(), s, HistoryConfirmation(native)); err != nil {
		t.Fatal(err)
	}
	waitReplaced(t, b)
}

func waitReplaced(t *testing.T, b *backend) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(liveMessages(t, b)) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("answer shown twice: %v", liveMessages(t, b))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Removed reasoning does not count toward the message limit, however many
// tool steps a turn takes, and message IDs are never reused.
func TestReplacedReasoningDoesNotExhaustMessageLimit(t *testing.T) {
	b, s, history := activeTurn(t)
	native := nativeTranscript("p")
	for n := range maxMessagesPerTurn + 5 {
		thought := fmt.Sprintf("thought %d", n)
		stream(t, b, s, "reasoning", thought)
		addThought(native, n+2, thought)
		commit(t, b, s, history, native)
	}
	if got := liveMessages(t, b); len(got) != 0 {
		t.Fatalf("live reasoning shown next to history: %v", got)
	}
	stream(t, b, s, "reasoning", "\n")
	if got := liveMessages(t, b); len(got) != 0 {
		t.Fatalf("trailing whitespace started a message: %v", got)
	}
	stream(t, b, s, "text", "answer")
	if got, want := liveMessages(t, b), []string{fmt.Sprintf("agy-live:%d", maxMessagesPerTurn+6)}; !slices.Equal(got, want) {
		t.Fatalf("live messages = %v, want %v", got, want)
	}
}
