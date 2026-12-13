package acpexec

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestCompactionUpdatePublishesPatch(t *testing.T) {
	for _, tc := range []struct{ name, update, status, summary, chunk string }{
		{"completion", `"sessionUpdate":"compaction_update","status":"completed","summary":null`, "completed", "null", ""},
		{"chunk", `"sessionUpdate":"compaction_summary_chunk","content":{"type":"text","text":"retained"}`, "", "", `{"type":"text","text":"retained"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var event providerprotocol.Event
			w := &wire{callbacks: callbacks{handlers: Handlers{Compaction: func(_ context.Context, p providerprotocol.SessionCompactionEvent) error {
				return PublishCompaction(p, func(e providerprotocol.Event, _ func()) error { event = e; return nil })
			}}}}
			raw := json.RawMessage(`{"sessionId":"thread","update":{"compactionId":"compact",` + tc.update + `}}`)
			if _, err := w.handle(t.Context(), acp.ClientMethodSessionUpdate, raw); err != nil {
				t.Fatal(err)
			}
			var got providerprotocol.SessionCompactionEvent
			if event.Type != providerprotocol.EventSessionCompaction || json.Unmarshal(event.Properties, &got) != nil {
				t.Fatalf("expected compaction event, got %+v", event)
			}
			if got.SessionID != "thread" || got.ID != "compact" || got.ObservedAt <= 0 || got.Status != tc.status || string(got.Summary) != tc.summary || string(got.Chunk) != tc.chunk {
				t.Fatalf("unexpected compaction patch: %+v", got)
			}
		})
	}
}

func TestCompactionRejectsMalformedPatchesAndReportsStorageFailure(t *testing.T) {
	want := errors.New("storage unavailable")
	var calls int
	var failed acp.SessionId
	w := &wire{callbacks: callbacks{
		handlers: Handlers{Compaction: func(context.Context, providerprotocol.SessionCompactionEvent) error { calls++; return want }},
		sessionFailed: func(id acp.SessionId, err error) {
			failed = id
			if !errors.Is(err, want) {
				t.Errorf("unexpected failure: %v", err)
			}
		},
	}}
	for _, update := range []string{
		`"sessionUpdate":"compaction_update","compactionId":"compact"`,
		`"sessionUpdate":"compaction_summary_chunk","compactionId":"compact","content":"not a block"`,
		`"sessionUpdate":"compaction_update","status":"completed"`,
		`"sessionUpdate":"compaction_update","compactionId":"compact","status":"completed","summary":"not a list"`,
	} {
		if _, err := w.handle(t.Context(), acp.ClientMethodSessionUpdate, json.RawMessage(`{"sessionId":"thread","update":{`+update+`}}`)); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 0 || failed != "" {
		t.Fatalf("malformed update reached storage: calls=%d, failed=%q", calls, failed)
	}
	raw := json.RawMessage(`{"sessionId":"thread","update":{"sessionUpdate":"compaction_update","compactionId":"compact","status":"completed"}}`)
	if _, err := w.handle(t.Context(), acp.ClientMethodSessionUpdate, raw); err == nil || calls != 1 || failed != "thread" {
		t.Fatalf("storage failure was not routed to the session: err=%v, calls=%d, failed=%q", err, calls, failed)
	}
}

func TestNoticeDispatchPreservesFieldsAndDropsInvalidNotices(t *testing.T) {
	var got []providerprotocol.SessionNotice
	w := &wire{callbacks: callbacks{handlers: Handlers{Notice: func(n NoticeNotification) {
		PublishNotice(n, func(event providerprotocol.SessionNotice) { got = append(got, event) })
	}}}}
	for _, raw := range []string{
		`{"sessionId":"thread","update":{"sessionUpdate":"notice","severity":"warning","title":"Heads up","description":"Details"}}`,
		`{"update":{"sessionUpdate":"notice","title":"No session"}}`,
		`{"sessionId":"thread","update":{"sessionUpdate":"notice","title":"  "}}`,
		`{"sessionId":"thread","update":{"sessionUpdate":"notice","title":"` + strings.Repeat("a", 1025) + `"}}`,
	} {
		if _, err := w.handle(t.Context(), acp.ClientMethodSessionUpdate, json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	want := providerprotocol.SessionNotice{SessionID: "thread", Severity: "warning", Title: "Heads up", Description: "Details"}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("notices = %+v, want only %+v", got, want)
	}
}
