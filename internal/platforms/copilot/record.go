package copilot

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
)

// record is the conversation in a session's events.jsonl. The Copilot SDK
// publishes the types of its events; unknown ones are skipped.
type record struct {
	conv             *acpexec.ReplayConverter
	models           map[string]string // message ID to model
	started, updated int64             // Unix milliseconds, or 0
	cwd, title       string
	// failure is why the last turn failed. Copilot ends such a turn as if it
	// had finished.
	failure, failureID string

	running  []acp.ToolCallId
	lastKind string // of the last part, to keep two answers in a row apart
}

type recordEvent struct {
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	Timestamp  string          `json:"timestamp"`
	AgentID    string          `json:"agentId"`    // a subagent's
	Checkpoint bool            `json:"checkpoint"` // a copy for Copilot's own replay
	Data       json.RawMessage `json:"data"`
}

func readRecord(ctx context.Context, root, id string) (*record, error) {
	f, err := os.Open(filepath.Join(sessionDir(root, id), eventsFile))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	events, assets, err := readEvents(ctx, f)
	if err != nil {
		return nil, err
	}
	r := &record{conv: acpexec.NewReplayConverter(id, 0), models: map[string]string{}}
	r.conv.KeepPrompts()
	for _, e := range events {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r.apply(id, e, assets)
	}
	return r, nil
}

// recordedDirectory is where the session started, or empty. It reads the record
// only up to the event that tells.
func recordedDirectory(ctx context.Context, root, id string) (string, error) {
	f, err := os.Open(filepath.Join(sessionDir(root, id), eventsFile))
	if err != nil {
		return "", err
	}
	defer f.Close()
	for lines := bufio.NewReader(f); ; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		line, err := lines.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		var e recordEvent
		if json.Unmarshal(line, &e) == nil && e.Type == "session.start" && e.AgentID == "" && !e.Checkpoint {
			return startOf(e).Context.CWD, nil
		}
	}
}

type sessionStart struct {
	StartTime time.Time
	Context   struct{ CWD string }
}

func startOf(e recordEvent) (data sessionStart) {
	_ = json.Unmarshal(e.Data, &data)
	return data
}

// readEvents returns the conversation's events without the ones that a rewind
// removed, and the stored images by ID.
func readEvents(ctx context.Context, in io.Reader) ([]recordEvent, map[string]string, error) {
	var events []recordEvent
	assets := map[string]string{}
	for lines := bufio.NewReader(in); ; {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		line, err := lines.ReadBytes('\n')
		if errors.Is(err, io.EOF) { // the rest of the line is still being written
			return events, assets, nil
		}
		if err != nil {
			return nil, nil, err
		}
		var e recordEvent
		// One damaged line must not hide the conversation.
		if json.Unmarshal(line, &e) != nil || e.AgentID != "" || e.Checkpoint {
			continue
		}
		switch e.Type {
		case "session.binary_asset":
			var asset struct{ AssetID, Data string }
			if json.Unmarshal(e.Data, &asset) == nil {
				assets[asset.AssetID] = asset.Data
			}
		case "session.snapshot_rewind":
			events = rewind(events, e.Data)
		case "session.start", "user.message", "assistant.message", "tool.execution_start", "tool.execution_complete",
			"session.error", "abort", "session.shutdown":
			events = append(events, e)
		}
	}
}

func rewind(events []recordEvent, raw json.RawMessage) []recordEvent {
	var data struct {
		UpToEventID string
		EventIDs    []string
	}
	if json.Unmarshal(raw, &data) != nil {
		return events
	}
	if len(data.EventIDs) != 0 {
		return slices.DeleteFunc(events, func(e recordEvent) bool { return slices.Contains(data.EventIDs, e.ID) })
	}
	if i := slices.IndexFunc(events, func(e recordEvent) bool { return e.ID == data.UpToEventID }); i >= 0 {
		return events[:i]
	}
	return events
}

func (r *record) apply(id string, e recordEvent, assets map[string]string) {
	at := int64(0)
	if t, err := time.Parse(time.RFC3339Nano, e.Timestamp); err == nil {
		at = t.UnixMilli()
	}
	r.conv.SetOrigin("", at)
	switch e.Type {
	case "session.start":
		if r.started != 0 { // the first one tells, as in recordedDirectory
			break
		}
		data := startOf(e)
		r.cwd, r.started = data.Context.CWD, at
		if !data.StartTime.IsZero() {
			r.started = data.StartTime.UnixMilli()
		}
	case "user.message":
		r.user(e, assets)
	case "assistant.message":
		r.assistant(id, e.Data)
	case "tool.execution_start":
		r.toolStart(e.Data)
	case "tool.execution_complete":
		r.toolComplete(e.Data)
	case "session.error":
		var data struct{ Message string }
		_ = json.Unmarshal(e.Data, &data)
		r.failure, r.failureID = data.Message, e.ID
		r.stopTools()
	case "abort", "session.shutdown":
		r.stopTools()
		return // closing a session is no activity
	}
	r.updated = max(r.updated, at)
}

func (r *record) user(e recordEvent, assets map[string]string) {
	var data struct {
		Content                 string
		Source                  string // set for text that a skill or another agent injected
		IsAutopilotContinuation bool
		Attachments             []struct{ MimeType, AssetID, Data string }
	}
	if json.Unmarshal(e.Data, &data) != nil || data.IsAutopilotContinuation ||
		strings.HasPrefix(data.Source, "skill-") || strings.HasPrefix(data.Source, "agent-") {
		return
	}
	r.stopTools()
	r.failure, r.lastKind = "", ""
	if r.title == "" {
		r.title = firstLine(data.Content)
	}
	message := acp.MessageId(e.ID) // keeps two prompts in a row apart
	chunk := func(block acp.ContentBlock) {
		u := acp.UpdateUserMessage(block)
		u.UserMessageChunk.MessageId = &message
		r.conv.Apply(u)
	}
	chunk(acp.TextBlock(data.Content))
	for _, file := range data.Attachments {
		image := file.Data
		if image == "" {
			image = assets[file.AssetID]
		}
		if image != "" && strings.HasPrefix(file.MimeType, "image/") {
			chunk(acp.ImageBlock(image, file.MimeType))
		}
	}
}

const maxTitle = 80

func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if runes := []rune(line); len(runes) > maxTitle {
		return string(runes[:maxTitle]) + "…"
	}
	return line
}

// assistant adds the answer of one model call. All answers between two prompts
// become one message, as in the live conversation; see liveUpdate.
func (r *record) assistant(id string, raw json.RawMessage) {
	var data struct{ Content, ReasoningText, Model string }
	if json.Unmarshal(raw, &data) != nil {
		return
	}
	r.failure = ""
	text := func(kind, text string, update func(string) acp.SessionUpdate) {
		if strings.TrimSpace(text) == "" {
			return
		}
		if r.lastKind == kind {
			text = "\n\n" + text
		}
		r.lastKind = kind
		r.conv.Apply(update(text))
	}
	text("reasoning", data.ReasoningText, acp.UpdateAgentThoughtText)
	text("text", data.Content, acp.UpdateAgentMessageText)
	if data.Model != "" && r.lastKind != "" {
		r.models[acpexec.MessageID(id, r.conv.Len()-1)] = data.Model
	}
}

func (r *record) toolStart(raw json.RawMessage) {
	var data struct {
		ToolCallID, ToolName, ToolTitle, MCPServerName, MCPToolName string
		Arguments                                                   json.RawMessage
	}
	if json.Unmarshal(raw, &data) != nil || data.ToolCallID == "" {
		return
	}
	call := acp.SessionUpdateToolCall{ToolCallId: acp.ToolCallId(data.ToolCallID), Title: data.ToolTitle,
		Kind: toolKind(data.ToolName), Status: acp.ToolCallStatusInProgress, RawInput: toolInput(data.Arguments)}
	if data.MCPServerName != "" && data.MCPToolName != "" {
		call.Kind = acp.ToolKind(data.MCPServerName + "_" + data.MCPToolName)
	}
	r.lastKind, r.running = "tool", append(r.running, call.ToolCallId)
	r.conv.Apply(acp.SessionUpdate{ToolCall: &call})
}

func (r *record) toolComplete(raw json.RawMessage) {
	var data struct {
		ToolCallID string
		Success    bool
		Result     struct{ Content string }
		Error      struct{ Message string }
	}
	if json.Unmarshal(raw, &data) != nil {
		return
	}
	call := acp.ToolCallId(data.ToolCallID)
	if !slices.Contains(r.running, call) {
		return
	}
	r.running = slices.DeleteFunc(r.running, func(c acp.ToolCallId) bool { return c == call })
	status, output := acp.ToolCallStatusCompleted, data.Result.Content
	if !data.Success {
		status = acp.ToolCallStatusFailed
		if data.Error.Message != "" {
			output = data.Error.Message
		}
	}
	r.finishTool(call, status, output)
}

func (r *record) finishTool(call acp.ToolCallId, status acp.ToolCallStatus, output string) {
	r.conv.Apply(acp.UpdateToolCall(call, acp.WithUpdateStatus(status),
		acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock(output))})))
}

// stopTools ends the tools that an interrupted turn left without a result.
func (r *record) stopTools() {
	for _, call := range r.running {
		r.finishTool(call, acp.ToolCallStatusFailed, "Stopped before it finished.")
	}
	r.running = nil
}

// toolKind maps Copilot's tools to the kinds it reports for them over ACP. A
// tool without one keeps its name.
func toolKind(name string) acp.ToolKind {
	switch name {
	case "bash", "powershell":
		return acp.ToolKindExecute
	case "view":
		return acp.ToolKindRead
	case "edit", "apply_patch":
		return acp.ToolKindEdit
	case "create":
		return "write"
	case "grep", "rg":
		return acp.ToolKindSearch
	case "web_fetch":
		return acp.ToolKindFetch
	}
	return acp.ToolKind(name)
}

// toolInput adds the names Ocman's own views know for Copilot's arguments, so
// an edit shows as a diff.
func toolInput(raw json.RawMessage) json.RawMessage {
	var input map[string]any
	if json.Unmarshal(raw, &input) != nil || input == nil {
		return raw
	}
	for from, to := range map[string]string{"old_str": "oldString", "new_str": "newString", "file_text": "content", "agent_type": "subagent_type"} {
		if v, ok := input[from]; ok {
			delete(input, from)
			input[to] = v
		}
	}
	out, err := json.Marshal(input)
	if err != nil {
		return raw
	}
	return out
}
