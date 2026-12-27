package claudeprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms/claude/provider/claudetest"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/providerprotocol"
)

const streamedPart = "prt_msg_long_0000"

// streamHarness opens a streamed reply without running a child.
func streamHarness(t *testing.T) (*liveHarness, *platformtest.EventRecorder, string, func(string)) {
	t.Helper()
	h := serveLive(t, claudetest.Fixture("plain.jsonl"), nil)
	headless := &platformtest.EventRecorder{}
	h.adapter.SetEventHandler(headless.Add)
	h.startWatching(t)
	id := h.create(t)
	p := &proc{id: id, busy: true, conv: &Converter{SessionID: id}, children: map[string]*Converter{}}
	feed := func(event string) {
		t.Helper()
		if err := h.live.handle(p, []byte(event)); err != nil {
			t.Fatal(err)
		}
	}
	feed(`{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_long","model":"haiku"}}}`)
	feed(`{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}}`)
	return h, headless, id, feed
}

func textDelta(text string) string {
	quoted, _ := json.Marshal(text)
	return fmt.Sprintf(`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%s}}}`, quoted)
}

func foldedText(t *testing.T, events []providerprotocol.Event, part string) string {
	t.Helper()
	text, err := platformtest.PartText(events)
	if err != nil {
		t.Fatal(err)
	}
	return text[part]
}

// A streamed chunk costs its own size, not the whole answer so far, and every
// reader still ends with the same text: one that saw all events, one that
// attached halfway through from a snapshot, and a later snapshot.
func TestStreamedTextPublishesDeltas(t *testing.T) {
	h, headless, id, feed := streamHarness(t)
	const chunks = 120
	var want strings.Builder
	chunk := func(i int) {
		text := fmt.Sprintf("chunk %d é😀 ", i)
		want.WriteString(text)
		feed(textDelta(text))
	}
	for i := range chunks / 2 {
		chunk(i)
	}
	browser := &platformtest.EventRecorder{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = h.adapter.ProxyEvents(ctx, id, browser, func() {}) }()
	t.Cleanup(func() { cancel(); <-done })
	half := want.String()
	waitFor(t, "browser snapshot", func() bool { return foldedText(t, browser.Events(), streamedPart) == half })
	for i := chunks / 2; i < chunks; i++ {
		chunk(i)
	}
	waitFor(t, "browser stream", func() bool { return foldedText(t, browser.Events(), streamedPart) == want.String() })
	waitFor(t, "headless stream", func() bool { return foldedText(t, headless.Events(), streamedPart) == want.String() })
	if got := foldedText(t, h.live.snapshot(id), streamedPart); got != want.String() {
		t.Fatalf("snapshot = %d bytes, want %d", len(got), want.Len())
	}
	published, full := 0, 0
	for _, e := range headless.Events() {
		published += len(e.Properties)
		if e.Type == "message.part.updated" {
			full++
		}
	}
	t.Logf("%d chunks, %d-byte answer: published %d bytes, %d full parts", chunks, want.Len(), published, full)
	if limit := want.Len() + chunks*256; published > limit || full != 1 {
		t.Fatalf("published %d bytes in %d full parts, want at most %d bytes and one full part", published, full, limit)
	}

	quoted, _ := json.Marshal(want.String())
	feed(fmt.Sprintf(`{"type":"assistant","message":{"id":"msg_long","model":"haiku","content":[{"type":"text","text":%s}]}}`, quoted))
	waitFor(t, "completed part", func() bool {
		events := browser.Events()
		return strings.Contains(string(events[len(events)-1].Properties), `"end"`)
	})
	for name, events := range map[string][]providerprotocol.Event{"browser": browser.Events(), "snapshot": h.live.snapshot(id)} {
		if got := foldedText(t, events, streamedPart); got != want.String() {
			t.Fatalf("%s after completion = %d bytes, want %d", name, len(got), want.Len())
		}
	}
}

// A chunk the spool could not take is carried by the next one, never lost.
func TestStreamedTextSurvivesFailedPublish(t *testing.T) {
	h, headless, id, feed := streamHarness(t)
	feed(textDelta("one "))
	restore := h.spoolDown(t, id)
	feed(textDelta("two "))
	restore()
	if got := foldedText(t, h.live.snapshot(id), streamedPart); got != "one " {
		t.Fatalf("snapshot holds unpublished text: %q", got)
	}
	feed(textDelta("three"))
	waitFor(t, "text after the outage", func() bool { return foldedText(t, headless.Events(), streamedPart) == "one two three" })
	if got := foldedText(t, h.live.snapshot(id), streamedPart); got != "one two three" {
		t.Fatalf("snapshot = %q", got)
	}
}

// A turn accepted mid-stream clears the view: a part it dropped is published
// whole again, so a snapshot never holds a delta without its part.
func TestStreamedTextRestartsAfterViewReset(t *testing.T) {
	h, headless, id, feed := streamHarness(t)
	feed(textDelta("one "))
	if err := h.live.sup.BeginTurn(id, func() {
		h.live.mu.Lock()
		defer h.live.mu.Unlock()
		h.live.clearViewLocked(id)
	}); err != nil {
		t.Fatal(err)
	}
	feed(textDelta("two"))
	if got := foldedText(t, h.live.snapshot(id), streamedPart); got != "one two" {
		t.Fatalf("snapshot = %q", got)
	}
	waitFor(t, "headless text", func() bool { return foldedText(t, headless.Events(), streamedPart) == "one two" })
}

// A part can also leave the view while its delta is on its way to the spool: the
// view must not then hold it, so the next chunk is whole.
func TestStreamedDeltaAfterViewResetIsNotRecorded(t *testing.T) {
	h, _, id, _ := streamHarness(t)
	h.live.mu.Lock()
	h.live.clearViewLocked(id)
	h.live.mu.Unlock()
	h.live.applyPart(id, viewEntry{key: "p:" + streamedPart, part: map[string]any{"text": "stale"}}, true)
	h.live.mu.Lock()
	defer h.live.mu.Unlock()
	if view := h.live.view[id]; len(view) != 0 {
		t.Fatalf("view = %+v", view)
	}
}

// A turn accepted while a chunk waits to be sequenced clears the view first.
// The chunk must then be whole: a reader whose snapshot was taken between the
// two replays only the events after the reset.
func TestStreamedTextIsWholeAfterAConcurrentReset(t *testing.T) {
	h, headless, id, feed := streamHarness(t)
	feed(textDelta("one "))
	entered, release := make(chan struct{}), make(chan struct{})
	reset, fed := make(chan error, 1), make(chan struct{})
	go func() {
		reset <- h.live.sup.BeginTurn(id, func() {
			close(entered)
			<-release
			h.live.mu.Lock()
			defer h.live.mu.Unlock()
			h.live.clearViewLocked(id)
		})
	}()
	<-entered
	go func() { defer close(fed); feed(textDelta("two")) }()
	time.Sleep(100 * time.Millisecond) // let the chunk reach the supervisor
	close(release)
	if err := <-reset; err != nil {
		t.Fatal(err)
	}
	<-fed
	waitFor(t, "headless text", func() bool { return foldedText(t, headless.Events(), streamedPart) == "one two" })
	events := headless.Events()
	after := slices.IndexFunc(events, func(e providerprotocol.Event) bool { return e.Type == "session.status" }) + 1
	if got := foldedText(t, events[after:], streamedPart); got != "one two" {
		t.Fatalf("replay after the reset = %q", got)
	}
	if got := foldedText(t, h.live.snapshot(id), streamedPart); got != "one two" {
		t.Fatalf("snapshot = %q", got)
	}
}
