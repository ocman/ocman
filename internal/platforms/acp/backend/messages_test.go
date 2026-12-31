package acpbackend

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func TestStreamGroupsReasoningAndTextByNativeMessage(t *testing.T) {
	b, s := testInteractionTurn(t)
	s.turn.prefix = "live"
	if err := b.publishUser(s, s.turn, "question"); err != nil {
		t.Fatal(err)
	}
	for _, update := range []struct{ session, kind, id, text string }{
		{foreignID, "agent_message_chunk", "foreign", "must not show"},
		{fakeID, "agent_thought_chunk", "", "think "},
		{fakeID, "agent_thought_chunk", "one", "ahead"},
		{fakeID, "agent_message_chunk", "one", "first answer"},
		{fakeID, "agent_message_chunk", "two", "second answer"},
		{fakeID, "agent_message_chunk", "two", ""},
	} {
		var notification acp.SessionNotification
		raw, err := json.Marshal(map[string]any{"sessionId": update.session, "update": map[string]any{
			"sessionUpdate": update.kind, "messageId": update.id, "content": map[string]string{"type": "text", "text": update.text},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &notification); err != nil {
			t.Fatal(err)
		}
		if err := b.update(s, notification); err != nil {
			t.Fatal(err)
		}
	}
	var snapshot providerprotocol.Snapshot
	path := "/sessions/" + fakeID
	call(t, b, http.MethodGet, path+"/snapshot", "", 200, &snapshot)
	type part struct{ ID, Type, Text string }
	var parts []part
	for _, ev := range snapshot.Events {
		if ev.Type != "message.part.updated" {
			continue
		}
		var p struct{ Part part }
		if err := json.Unmarshal(ev.Properties, &p); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, p.Part)
	}
	want := []part{{"live:user:text", "text", "question"}, {"live:1:text", "text", "first answer"},
		{"live:1:reasoning", "reasoning", "think ahead"}, {"live:2:text", "text", "second answer"}}
	if !slices.Equal(parts, want) {
		t.Fatalf("snapshot parts = %+v, want %+v", parts, want)
	}
	var lifecycle platforms.SessionLifecycle
	call(t, b, http.MethodGet, path+"/lifecycle", "", 200, &lifecycle)
	if lifecycle.LatestMessageID != "live:2" || lifecycle.LatestMessageRole != "assistant" {
		t.Fatalf("streamed lifecycle = %+v", lifecycle)
	}
}

func TestStreamLimitsDoNotPublishRejectedChunks(t *testing.T) {
	full := make([]messageView, maxMessagesPerTurn)
	full[len(full)-1].streamID = "previous-native-message"
	for _, tc := range []struct {
		name, text, failure string
		view                []messageView
	}{
		{"message count", "another message", "too many messages", full},
		{"combined text and reasoning bytes", "one byte too many", "streaming limit", []messageView{{text: strings.Repeat("a", maxTextBytes/2), thought: strings.Repeat("b", maxTextBytes/2)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, s := testInteractionTurn(t)
			s.view = slices.Clone(tc.view)
			id := "new-native-message"
			if err := b.chunk(s, s.turn, "text", tc.text, &id); err == nil || !strings.Contains(err.Error(), tc.failure) {
				t.Fatalf("chunk error = %v, want %q", err, tc.failure)
			}
			if !reflect.DeepEqual(s.view, tc.view) || len(replay(t, b)) != 0 {
				t.Fatal("rejected chunk mutated live state or published a replay event")
			}
		})
	}
}
