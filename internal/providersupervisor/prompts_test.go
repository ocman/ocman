package providersupervisor

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestPromptStoreLifecycle(t *testing.T) {
	if err := ValidatePermissionReply("once"); err != nil {
		t.Fatal(err)
	}
	if err := ValidatePermissionReply("bogus"); err == nil {
		t.Fatal("accepted invalid reply")
	}

	sup := New(Backend{
		Hello: providerprotocol.Hello{ProtocolVersion: providerprotocol.CurrentVersion, PlatformID: "fake"},
	})
	store := &PromptStore{
		Sup:          sup,
		PlatformName: "fake",
	}

	var delivered any
	pr := &Prompt{
		ID: "per_1", SessionID: "s1",
		Props:    map[string]any{"id": "per_1", "sessionID": "s1"},
		Resolved: make(chan struct{}),
		Deliver:  func(v any) error { delivered = v; return nil },
	}
	if err := store.Ask("permission.asked", pr); err != nil {
		t.Fatal(err)
	}
	if !store.HasSession("s1") || len(store.Pending("s1", false)) != 1 || len(store.Pending("s1", true)) != 0 {
		t.Fatalf("unexpected store state after Ask")
	}
	if len(store.Pending("", false)) != 0 || len(store.PendingAll(false)) != 1 {
		t.Fatalf("blank session filter must be exact while PendingAll lists all: blank=%v all=%v", store.Pending("", false), store.PendingAll(false))
	}

	// Concurrent answer guard returns 409.
	store.SetAnswering(pr, true)
	if err := store.Answer("per_1", false, func(*Prompt) any { return "ok" }, "permission.replied", func(*Prompt) map[string]any {
		return map[string]any{"sessionID": "s1", "requestID": "per_1", "reply": "once"}
	}); (Replies{}).ErrStatus(err) != http.StatusConflict {
		t.Fatalf("expected 409, got %v", err)
	}
	store.SetAnswering(pr, false)

	// Wrong kind returns ErrNotFound.
	if err := store.Answer("per_1", true, func(*Prompt) any { return nil }, "question.replied", func(*Prompt) map[string]any { return nil }); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("wrong kind err=%v", err)
	}

	// An answer whose record would be refused is not delivered, and the prompt
	// stays answerable.
	if err := store.Answer("per_1", false, func(*Prompt) any { return "huge" }, "permission.replied", func(*Prompt) map[string]any {
		return map[string]any{"sessionID": "s1", "requestID": "per_1", "reply": strings.Repeat("a", providerprotocol.MaxEventBytes)}
	}); (Replies{}).ErrStatus(err) != http.StatusRequestEntityTooLarge || delivered != nil || store.HasResolving("s1") {
		t.Fatalf("oversized answer: err=%v delivered=%v resolving=%v", err, delivered, store.HasResolving("s1"))
	}

	// Successful answer delivers and records, removing prompt and closing Resolved.
	if err := store.Answer("per_1", false, func(*Prompt) any { return "allowed" }, "permission.replied", func(*Prompt) map[string]any {
		return map[string]any{"sessionID": "s1", "requestID": "per_1", "reply": "once"}
	}); err != nil {
		t.Fatal(err)
	}
	if delivered != "allowed" || store.Len() != 0 {
		t.Fatalf("delivered=%v len=%d", delivered, store.Len())
	}
	select {
	case <-pr.Resolved:
	default:
		t.Fatal("Resolved not closed")
	}

	// CancelPrompt and CancelMatching resolve pending prompts.
	pr2 := &Prompt{ID: "que_1", SessionID: "s1", Question: true, Props: map[string]any{"id": "que_1", "sessionID": "s1"}, Resolved: make(chan struct{})}
	if err := store.Ask("question.asked", pr2); err != nil {
		t.Fatal(err)
	}
	if err := store.CancelPrompt("que_1"); err != nil {
		t.Fatal(err)
	}
	if store.Len() != 0 {
		t.Fatalf("CancelPrompt left %d prompts", store.Len())
	}

	pr3 := &Prompt{ID: "per_2", SessionID: "s2", Props: map[string]any{"id": "per_2", "sessionID": "s2"}, Resolved: make(chan struct{})}
	if err := store.Ask("permission.asked", pr3); err != nil {
		t.Fatal(err)
	}
	store.CancelMatching(false, func(p *Prompt) bool { return p.SessionID == "s2" })
	if store.Len() != 0 {
		t.Fatalf("CancelMatching left %d prompts", store.Len())
	}
}
