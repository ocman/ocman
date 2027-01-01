package acpexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// ElicitationRequest is a form question scoped to a session.
type ElicitationRequest struct {
	SessionID  acp.SessionId
	ToolCallID acp.ToolCallId
	Form       *ElicitationForm
}

// ElicitationForm keeps the requested schema as the agent sent it. The SDK's
// typed schema drops members it does not know, which would hide unsupported
// constraints from ParseElicitationSchema instead of refusing them.
type ElicitationForm struct {
	Message         string          `json:"message"`
	RequestedSchema json.RawMessage `json:"requestedSchema"`
}

type wire struct {
	conn      *acp.Connection
	callbacks callbacks
	quota     bool // the agent advertised agentCapabilities.quota

	drained   chan struct{} // closed once every update before the disconnect was handled
	drainOnce sync.Once
}

// drainedMethod is a notification ocman adds after the agent's last output. The
// SDK handles notifications in order, so this one marks the end of the rest.
const drainedMethod = "_ocman/drained"

// drainTimeout bounds the wait for those updates, in case a handler is stuck.
const drainTimeout = 5 * time.Second

// markedOutput adds drainedMethod to the end of an agent's output.
type markedOutput struct {
	io.Reader
	mark io.Reader // set at the end of the output
	err  error     // why the output ended
}

func (o *markedOutput) Read(b []byte) (int, error) {
	if o.mark == nil {
		n, err := o.Reader.Read(b)
		if err == nil {
			return n, nil
		}
		o.err = err
		// The agent can have stopped in the middle of a line.
		o.mark = strings.NewReader("\n" + `{"jsonrpc":"2.0","method":"` + drainedMethod + `"}` + "\n")
		if n != 0 {
			return n, nil
		}
	}
	if n, _ := o.mark.Read(b); n != 0 || len(b) == 0 {
		return n, nil
	}
	return 0, o.err
}

func newWire(cb callbacks, input io.Writer, output io.Reader, logger *slog.Logger) *wire {
	w := &wire{callbacks: cb, drained: make(chan struct{})}
	w.conn = acp.NewConnection(w.handle, input, &markedOutput{Reader: output})
	w.conn.SetLogger(logger)
	return w
}

func (w *wire) handle(ctx context.Context, method string, raw json.RawMessage) (any, *acp.RequestError) {
	var result any
	var err error
	switch method {
	case drainedMethod:
		w.drainOnce.Do(func() { close(w.drained) })
	case acp.ClientMethodSessionUpdate:
		if w.handleNotice(raw) {
			break
		}
		if handled, planErr := w.handlePlan(ctx, raw); handled {
			err = planErr
			break
		}
		if handled, compactionErr := w.handleCompaction(ctx, raw); handled {
			err = compactionErr
			break
		}
		if w.callbacks.handlers.Subagent != nil && bytes.Contains(raw, []byte("subagent_update")) {
			var kind struct {
				Update struct {
					Kind string `json:"sessionUpdate"`
				} `json:"update"`
			}
			if err := json.Unmarshal(raw, &kind); err != nil {
				return nil, acp.NewInvalidParams(nil)
			}
			if kind.Update.Kind == "subagent_update" {
				var p SubagentNotification
				if err := json.Unmarshal(raw, &p); err != nil || p.SessionID == "" || p.Update.SessionID == "" {
					return nil, acp.NewInvalidParams(nil)
				}
				err = w.callbacks.handlers.Subagent(ctx, p)
				if err != nil && w.callbacks.failed != nil {
					w.callbacks.failed(err)
				}
				break
			}
		}
		var p acp.SessionNotification
		if err := decodeACP(raw, &p); err != nil {
			return nil, err
		}
		err = w.callbacks.SessionUpdate(ctx, p)
	case acp.ClientMethodSessionRequestPermission:
		var p acp.RequestPermissionRequest
		if err := decodeACP(raw, &p); err != nil {
			return nil, err
		}
		result, err = w.callbacks.RequestPermission(ctx, p)
	case acp.ClientMethodElicitationCreate:
		if w.callbacks.handlers.Elicitation == nil {
			return nil, acp.NewMethodNotFound(method)
		}
		var p struct {
			Mode       string         `json:"mode"`
			SessionID  acp.SessionId  `json:"sessionId"`
			ToolCallID acp.ToolCallId `json:"toolCallId"`
			ElicitationForm
		}
		if err := json.Unmarshal(raw, &p); err != nil || p.Mode != "form" || p.SessionID == "" || !bytes.HasPrefix(p.RequestedSchema, []byte("{")) {
			return nil, acp.NewInvalidParams(map[string]any{"error": "session-scoped form required"})
		}
		result, err = w.callbacks.handlers.Elicitation(ctx, ElicitationRequest{SessionID: p.SessionID, ToolCallID: p.ToolCallID, Form: &p.ElicitationForm})
	default:
		return nil, acp.NewMethodNotFound(method)
	}
	if err == nil {
		return result, nil
	}
	var rpc *acp.RequestError
	if errors.As(err, &rpc) {
		return nil, rpc
	}
	return nil, acp.NewInternalError(map[string]any{"error": err.Error()})
}

func decodeACP(raw json.RawMessage, value interface{ Validate() error }) *acp.RequestError {
	if err := json.Unmarshal(raw, value); err != nil {
		return acp.NewInvalidParams(map[string]any{"error": err.Error()})
	}
	if err := value.Validate(); err != nil {
		return acp.NewInvalidParams(map[string]any{"error": err.Error()})
	}
	return nil
}

func (w *wire) Done() <-chan struct{} { return w.conn.Done() }

func (w *wire) Initialize(ctx context.Context, p acp.InitializeRequest) (acp.InitializeResponse, error) {
	if w.callbacks.handlers.Subagent != nil || w.callbacks.handlers.Notice != nil || w.callbacks.handlers.Plan != nil || w.callbacks.handlers.Compaction != nil {
		// Add the extension without advertising unsupported filesystem/terminal
		// operations or discarding the SDK's other negotiated capabilities.
		data, err := json.Marshal(p)
		if err != nil {
			return acp.InitializeResponse{}, err
		}
		var request map[string]any
		if err := json.Unmarshal(data, &request); err != nil {
			return acp.InitializeResponse{}, err
		}
		capabilities, _ := request["clientCapabilities"].(map[string]any)
		if capabilities == nil {
			capabilities = map[string]any{}
		}
		if w.callbacks.handlers.Subagent != nil {
			capabilities["subagents"] = map[string]any{}
		}
		if w.callbacks.handlers.Plan != nil {
			capabilities["plan"] = map[string]any{}
		}
		if w.callbacks.handlers.Notice != nil || w.callbacks.handlers.Compaction != nil {
			session, _ := capabilities["session"].(map[string]any)
			if session == nil {
				session = map[string]any{}
			}
			if w.callbacks.handlers.Notice != nil {
				session["notices"] = map[string]any{}
			}
			if w.callbacks.handlers.Compaction != nil {
				session["compaction"] = map[string]any{}
			}
			capabilities["session"] = session
		}
		request["clientCapabilities"] = capabilities
		return w.negotiate(ctx, request)
	}
	return w.negotiate(ctx, p)
}

// negotiate keeps the capabilities the SDK does not know before decoding.
func (w *wire) negotiate(ctx context.Context, request any) (acp.InitializeResponse, error) {
	var info acp.InitializeResponse
	raw, err := acp.SendRequest[json.RawMessage](w.conn, ctx, acp.AgentMethodInitialize, request)
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return info, acp.NewInternalError(map[string]any{"error": err.Error()})
	}
	w.quota = advertisesQuota(raw)
	return info, nil
}

func (w *wire) Authenticate(ctx context.Context, p acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	return acp.SendRequest[acp.AuthenticateResponse](w.conn, ctx, acp.AgentMethodAuthenticate, p)
}

func (w *wire) NewSession(ctx context.Context, p acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	return acp.SendRequest[acp.NewSessionResponse](w.conn, ctx, acp.AgentMethodSessionNew, p)
}

func (w *wire) LoadSession(ctx context.Context, p acp.LoadSessionRequest) (acp.LoadSessionResponse, error) {
	return acp.SendRequest[acp.LoadSessionResponse](w.conn, ctx, acp.AgentMethodSessionLoad, p)
}

func (w *wire) ResumeSession(ctx context.Context, p acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	return acp.SendRequest[acp.ResumeSessionResponse](w.conn, ctx, acp.AgentMethodSessionResume, p)
}

func (w *wire) ListSessions(ctx context.Context, p acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	return acp.SendRequest[acp.ListSessionsResponse](w.conn, ctx, acp.AgentMethodSessionList, p)
}

func (w *wire) CloseSession(ctx context.Context, p acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	return acp.SendRequest[acp.CloseSessionResponse](w.conn, ctx, acp.AgentMethodSessionClose, p)
}

func (w *wire) DeleteSession(ctx context.Context, p acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	return acp.SendRequest[acp.DeleteSessionResponse](w.conn, ctx, acp.AgentMethodSessionDelete, p)
}

func (w *wire) Prompt(ctx context.Context, p acp.PromptRequest) (acp.PromptResponse, error) {
	result, err := acp.SendRequest[acp.PromptResponse](w.conn, ctx, acp.AgentMethodSessionPrompt, p)
	if err != nil && ctx.Err() != nil {
		cancelCtx, cancel := context.WithTimeout(context.Background(), sessionCancelTimeout)
		_ = w.Cancel(cancelCtx, acp.CancelNotification{SessionId: p.SessionId})
		cancel()
	} else if err != nil {
		w.drain(ctx)
	}
	return result, err
}

// drain waits for the updates that arrived before a disconnect. The SDK fails
// requests right away then, while those updates are still queued.
func (w *wire) drain(ctx context.Context) {
	select {
	case <-w.Done():
	default:
		return
	}
	timeout := time.NewTimer(drainTimeout)
	defer timeout.Stop()
	select {
	case <-w.drained:
	case <-ctx.Done():
	case <-timeout.C:
	}
}

func (w *wire) Cancel(ctx context.Context, p acp.CancelNotification) error {
	return w.conn.SendNotification(ctx, acp.AgentMethodSessionCancel, p)
}

func (w *wire) SetSessionConfigOption(ctx context.Context, p acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	return acp.SendRequest[acp.SetSessionConfigOptionResponse](w.conn, ctx, acp.AgentMethodSessionSetConfigOption, p)
}

func (w *wire) UnstableForkSession(ctx context.Context, p acp.UnstableForkSessionRequest) (acp.UnstableForkSessionResponse, error) {
	return acp.SendRequest[acp.UnstableForkSessionResponse](w.conn, ctx, acp.AgentMethodSessionFork, p)
}

func (w *wire) CallExtension(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if !strings.HasPrefix(method, "_") {
		return nil, acp.NewInvalidParams(map[string]any{"error": "extension method must start with _"})
	}
	return acp.SendRequest[json.RawMessage](w.conn, ctx, method, params)
}
