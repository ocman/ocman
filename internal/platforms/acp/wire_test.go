package acpexec

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
)

func TestWireScopedElicitation(t *testing.T) {
	var received ElicitationRequest
	w := &wire{callbacks: callbacks{handlers: Handlers{Elicitation: func(_ context.Context, p ElicitationRequest) (acp.CreateElicitationResponse, error) {
		received = p
		return acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{}}, nil
	}}}}
	raw := []byte(`{"mode":"form","sessionId":"session-b","toolCallId":"tool-b","message":"Question","requestedSchema":{"type":"object","properties":{"x":{"type":"string","x-future":true}}}}`)
	if _, err := w.handle(t.Context(), acp.ClientMethodElicitationCreate, raw); err != nil {
		t.Fatal(err)
	}
	if received.SessionID != "session-b" || received.ToolCallID != "tool-b" || received.Form.Message != "Question" {
		t.Fatalf("scope lost: %+v", received)
	}
	// Members the SDK does not know must survive so strict parsing refuses them.
	if _, err := ParseElicitationSchema(received.Form.RequestedSchema, ElicitationParseOptions{StrictConstraints: true}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("unknown constraint was hidden: %v", err)
	}
	for _, raw := range []string{
		`{broken`,
		`{"mode":"form","message":"Q","requestedSchema":{"type":"object","properties":{}}}`,
		`{"mode":"form","sessionId":"s","message":"Q"}`,
		`{"mode":"form","sessionId":"s","message":"Q","requestedSchema":null}`,
		`{"mode":"form","sessionId":"s","message":"Q","requestedSchema":[]}`,
		`{"mode":"url","sessionId":"s","message":"Q","url":"https://example.com","elicitationId":"e"}`,
	} {
		received = ElicitationRequest{}
		if _, err := w.handle(t.Context(), acp.ClientMethodElicitationCreate, []byte(raw)); err == nil || received.Form != nil {
			t.Fatalf("accepted unscoped/unsupported form: %s", raw)
		}
	}
	w.callbacks.handlers.Elicitation = nil
	if _, err := w.handle(t.Context(), acp.ClientMethodElicitationCreate, raw); err == nil || err.Code != -32601 {
		t.Fatal(err)
	}
}

func TestWireValidationAndHandlerErrors(t *testing.T) {
	w := &wire{callbacks: callbacks{handlers: Handlers{Update: func(context.Context, acp.SessionNotification) error { return errors.New("failed") }}}}
	for _, method := range []string{acp.ClientMethodSessionUpdate, acp.ClientMethodSessionRequestPermission} {
		if _, err := w.handle(t.Context(), method, []byte(`{broken`)); err == nil || err.Code != -32602 {
			t.Fatal(err)
		}
	}
	if _, err := w.handle(t.Context(), acp.ClientMethodSessionUpdate, []byte(`{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"x"}}}`)); err == nil || err.Code != -32603 {
		t.Fatal(err)
	}
	permission := []byte(`{"sessionId":"s","toolCall":{"toolCallId":"t"},"options":[]}`)
	if _, err := w.handle(t.Context(), acp.ClientMethodSessionRequestPermission, permission); err != nil {
		t.Fatal(err)
	}
	w.callbacks.handlers.Permission = func(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
		return acp.RequestPermissionResponse{}, errors.Join(errors.New("outer"), acp.NewAuthRequired(nil))
	}
	if _, err := w.handle(t.Context(), acp.ClientMethodSessionRequestPermission, permission); err == nil || err.Code != -32000 {
		t.Fatal(err)
	}
	if err := decodeACP(json.RawMessage(`{}`), &invalidACP{}); err == nil {
		t.Fatal("validation error ignored")
	}
}

type invalidACP struct{}

func TestWireSessionNoticeDoesNotEnterSessionUpdates(t *testing.T) {
	var got NoticeNotification
	w := &wire{callbacks: callbacks{handlers: Handlers{Notice: func(n NoticeNotification) { got = n }}}}
	for _, raw := range []string{
		`{"sessionId":"s","update":{"sessionUpdate":"notice","severity":"info","title":" "}}`,
		`{"sessionId":"s","update":{"sessionUpdate":"notice","severity":"future","title":"Valid","description":null}}`,
	} {
		if _, err := w.handle(t.Context(), acp.ClientMethodSessionUpdate, json.RawMessage(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if got.SessionID != "s" || got.Update.Title != "Valid" || got.Update.Severity != "future" {
		t.Fatalf("notice = %+v", got)
	}
}

func (*invalidACP) Validate() error { return errors.New("invalid") }

func TestSessionConfigForkAndExtensions(t *testing.T) {
	c := startTestClient(t, "normal", Handlers{})
	if _, err := c.SetConfigOption(testContext(t), acp.SetSessionConfigOptionRequest{ValueId: &acp.SetSessionConfigOptionValueId{SessionId: "s", ConfigId: "model", Value: "m"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CallExtension(testContext(t), "_session/test", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CallExtension(testContext(t), "session/test", nil); err == nil {
		t.Fatal("non-extension method accepted")
	}
	result, err := c.ForkSession(testContext(t), acp.UnstableForkSessionRequest{SessionId: "s", Cwd: t.TempDir()})
	if err != nil || result.SessionId != "forked" {
		t.Fatalf("%+v %v", result, err)
	}
	if _, err := c.ForkSession(testContext(t), acp.UnstableForkSessionRequest{Cwd: "relative"}); err == nil {
		t.Fatal("relative fork accepted")
	}
	c = startTestClient(t, "no-capabilities", Handlers{})
	if _, err := c.ForkSession(testContext(t), acp.UnstableForkSessionRequest{}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatal(err)
	}
}

// Codex approvals are named from the calls announced before them, so a request
// must not overtake an update that is still being recorded.
func TestPermissionWaitsForEarlierUpdates(t *testing.T) {
	agentIn, clientOut := io.Pipe()
	clientIn, agentOut := io.Pipe()
	t.Cleanup(func() { _ = clientOut.Close(); _ = agentOut.Close() })
	updating, release := make(chan struct{}), make(chan struct{})
	var recorded atomic.Bool
	asked := make(chan bool, 1)
	newWire(callbacks{handlers: Handlers{
		Update: func(context.Context, acp.SessionNotification) error {
			close(updating)
			<-release
			recorded.Store(true)
			return nil
		},
		Permission: func(context.Context, acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
			asked <- recorded.Load()
			return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
		},
	}}, clientOut, clientIn, slog.New(slog.DiscardHandler))
	go func() { _, _ = io.Copy(io.Discard, agentIn) }()
	for _, message := range []string{
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"m1","title":"x"}}}`,
		`{"jsonrpc":"2.0","id":1,"method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"m1"},"options":[]}}`,
	} {
		if _, err := io.WriteString(agentOut, message+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	<-updating
	select {
	case <-asked:
		t.Fatal("the request overtook an unfinished update")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case ok := <-asked:
		if !ok {
			t.Fatal("the request ran before the update was recorded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request never ran")
	}
}
