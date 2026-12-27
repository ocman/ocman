package codexprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// streamHarness opens a turn whose reply chunks are fed as ACP updates.
func streamHarness(t *testing.T) (*harness, func(string) error) {
	t.Helper()
	h := newHarness(t, scripted)
	h.start("thr")
	h.b.acp.turns["thr"] = &acpTurn{conv: &Converter{SessionID: "thr"}, items: map[string]*acpItem{}, started: 1000, userSeeded: true}
	return h, func(text string) error {
		quoted, _ := json.Marshal(text)
		var event acp.SessionNotification
		if err := json.Unmarshal(fmt.Appendf(nil, `{"sessionId":"thr","update":{"sessionUpdate":"agent_message_chunk","messageId":"a1","content":{"type":"text","text":%s}}}`, quoted), &event); err != nil {
			t.Fatal(err)
		}
		return h.b.acp.update(t.Context(), event)
	}
}

func partText(t *testing.T, events []providerprotocol.Event) string {
	t.Helper()
	text, err := platformtest.PartText(events)
	if err != nil {
		t.Fatal(err)
	}
	return text["prt_a1"]
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// A streamed chunk costs its own size, not the whole answer so far, and every
// reader still ends with the same text: one that saw all events, one that
// attached halfway through from a snapshot, and a later snapshot.
func TestStreamedTextPublishesDeltas(t *testing.T) {
	h, feed := streamHarness(t)
	const chunks = 120
	var want strings.Builder
	chunk := func(i int) {
		text := fmt.Sprintf("chunk %d é😀 ", i)
		want.WriteString(text)
		if err := feed(text); err != nil {
			t.Fatal(err)
		}
	}
	for i := range chunks / 2 {
		chunk(i)
	}
	adapter, err := provider.New(t.Context(), h.socket)
	if err != nil {
		t.Fatal(err)
	}
	browser := &platformtest.EventRecorder{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = adapter.ProxyEvents(ctx, "thr", browser, func() {}) }()
	t.Cleanup(func() { cancel(); <-done; adapter.Close() })
	half := want.String()
	eventually(t, "browser snapshot", func() bool { return partText(t, browser.Events()) == half })
	for i := chunks / 2; i < chunks; i++ {
		chunk(i)
	}
	eventually(t, "browser stream", func() bool { return partText(t, browser.Events()) == want.String() })
	var events []providerprotocol.Event
	eventually(t, "replayed stream", func() bool {
		for len(h.events) > 0 {
			events = append(events, <-h.events)
		}
		return partText(t, events) == want.String()
	})
	if got := partText(t, h.b.snapshot("thr")); got != want.String() {
		t.Fatalf("snapshot = %d bytes, want %d", len(got), want.Len())
	}
	published, full := 0, 0
	for _, e := range events {
		published += len(e.Properties)
		if e.Type == "message.part.updated" {
			full++
		}
	}
	t.Logf("%d chunks, %d-byte answer: published %d bytes, %d full parts", chunks, want.Len(), published, full)
	if limit := want.Len() + chunks*256; published > limit || full != 1 {
		t.Fatalf("published %d bytes in %d full parts, want at most %d bytes and one full part", published, full, limit)
	}
}

// Failed chunks fall back to one queued whole part. Queueing deltas under the
// part's key would keep only the last of them.
func TestStreamedTextSurvivesFailedPublish(t *testing.T) {
	h, feed := streamHarness(t)
	if err := feed("one "); err != nil {
		t.Fatal(err)
	}
	restore := breakSpool(t, h)
	for _, text := range []string{"two ", "three "} {
		if err := feed(text); err == nil {
			t.Error("a chunk that could not be persisted was accepted")
		}
		h.b.publicationMu.Lock()
		queued := h.b.pending["thr"]
		if len(queued) != 1 || queued[0].event.Type != "message.part.updated" {
			t.Errorf("queued = %+v, want one whole part", queued)
		}
		h.b.publicationMu.Unlock()
	}
	restore()
	h.next("message.part.updated", func(p map[string]any) bool { return part(p)["text"] == "one two three " })
	eventually(t, "recovered publication", func() bool { return partText(t, h.b.snapshot("thr")) == "one two three " })
	if err := feed("four"); err != nil {
		t.Fatal(err)
	}
	if delta := h.next("message.part.delta", nil); delta["delta"] != "four" || delta["partID"] != "prt_a1" {
		t.Fatalf("delta = %+v", delta)
	}
	if got := partText(t, h.b.snapshot("thr")); got != "one two three four" {
		t.Fatalf("snapshot = %q", got)
	}
}

// A part can leave the view while its delta is on its way to the spool: the
// view must not then hold it, so the next chunk is whole.
func TestStreamedDeltaAfterViewResetIsNotRecorded(t *testing.T) {
	h, feed := streamHarness(t)
	h.b.applyPart("thr", viewEntry{key: "p:prt_a1", part: map[string]any{"text": "stale"}}, true)
	if view := h.b.sessions["thr"].view; len(view) != 0 {
		t.Fatalf("view = %+v", view)
	}
	if err := feed("whole"); err != nil {
		t.Fatal(err)
	}
	h.next("message.part.updated", func(p map[string]any) bool { return part(p)["text"] == "whole" })
}

// Long text keeps streaming as deltas until the whole part must be truncated.
func TestStreamedTextStopsAtTheTruncationLimit(t *testing.T) {
	h, feed := streamHarness(t)
	limit := providerprotocol.MaxEventBytes / 2
	for _, text := range []string{strings.Repeat("a", limit-4096), "still a delta", strings.Repeat("b", 8192)} {
		if err := feed(text); err != nil {
			t.Fatal(err)
		}
	}
	h.next("message.part.updated", nil)
	if p := h.next("message.part.delta", nil); p["delta"] != "still a delta" {
		t.Fatalf("delta = %v", p["delta"])
	}
	h.next("message.part.updated", func(p map[string]any) bool {
		return strings.HasSuffix(part(p)["text"].(string), "[Codex output truncated]")
	})
	if got := partText(t, h.b.snapshot("thr")); !strings.HasSuffix(got, "[Codex output truncated]") {
		t.Fatalf("snapshot = %d bytes without the notice", len(got))
	}
}
