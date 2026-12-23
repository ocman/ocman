package antigravityhistory

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/db"
)

type transcriptToolCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

type transcriptStep struct {
	Index     *uint64              `json:"step_index"`
	Type      string               `json:"type"`
	Source    string               `json:"source"`
	Status    string               `json:"status"`
	Error     string               `json:"error"`
	At        time.Time            `json:"created_at"`
	Model     string               `json:"model"`
	Content   string               `json:"content"`
	Thinking  string               `json:"thinking"`
	ToolCalls []transcriptToolCall `json:"tool_calls"`
}

// maxRecord bounds one transcript line in memory.
const maxRecord = 8 << 20

func transcriptPath(id string) (string, error) {
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		return "", errors.New("unexpected native conversation ID")
	}
	return filepath.Join("brain", id, ".system_generated", "logs", "transcript.jsonl"), nil
}

func (i *Index) HistorySnapshot(ctx context.Context, id string) (*db.HistorySnapshot, error) {
	path, err := transcriptPath(id)
	if err != nil {
		return nil, indexError(err)
	}
	root, err := i.openRoot()
	if err != nil {
		return nil, indexError(err)
	}
	defer root.Close()
	file, before, err := openRegular(root, path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, indexError(err)
	}
	if file != nil {
		defer file.Close()
	}
	session, modified, err := i.readMetadata(ctx, root, id)
	if err != nil {
		return nil, err
	}
	// The text log is a projection, and a conversation may not have one yet.
	// Missing records must never authorize removal of previously imported rows.
	snapshot := &db.HistorySnapshot{Session: *session, Partial: true, ProjectDirectory: session.Directory, Version: historyVersion(modified, before)}
	if file != nil {
		err = readTranscript(ctx, file, snapshot)
	}
	after, statErr := fileFingerprint(root, path)
	if statErr != nil || before != after {
		return nil, db.ErrHistoryChanged
	}
	if err != nil {
		return nil, err
	}
	if snapshot.Session.TimeCreated == 0 {
		snapshot.Session.TimeCreated = fallbackCreated(session)
	}
	return snapshot, nil
}

// TranscriptStamp identifies the content of id's transcript by its file
// fingerprint and modification time in Unix milliseconds. It leaves out the
// summary index, whose timestamps agy rewrites for untouched conversations. It
// reports false when there is no readable transcript.
func (i *Index) TranscriptStamp(id string) (string, int64, bool) {
	path, err := transcriptPath(id)
	if err != nil {
		return "", 0, false
	}
	root, err := i.openRoot()
	if err != nil {
		return "", 0, false
	}
	defer root.Close()
	fp, err := fileFingerprint(root, path)
	if err != nil || !fp.present {
		return "", 0, false
	}
	return historyVersion("", fp), time.Unix(0, fp.mtime).UnixMilli(), true
}

// FirstStepTime reads only the first timestamped record of id's native
// transcript, returning 0 when the transcript is absent or has no timestamp.
func (i *Index) FirstStepTime(ctx context.Context, id string) (int64, error) {
	path, err := transcriptPath(id)
	if err != nil {
		return 0, indexError(err)
	}
	root, err := i.openRoot()
	if err != nil {
		return 0, indexError(err)
	}
	defer root.Close()
	file, _, err := openRegular(root, path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, indexError(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), maxRecord)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		step, err := parseStep(scanner.Bytes())
		if err != nil {
			return 0, err
		}
		if !step.At.IsZero() {
			return step.At.UnixMilli(), nil
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, indexError(err)
	}
	return 0, nil
}

// Ingestion stores the snapshot's creation time as-is, so a conversation
// without timestamped transcript steps must not report zero. The summary has
// no creation time; its earliest known activity bounds it from above.
func fallbackCreated(session *db.Session) int64 {
	if session.LastUserPromptAt != 0 && (session.TimeUpdated == 0 || session.LastUserPromptAt < session.TimeUpdated) {
		return session.LastUserPromptAt
	}
	return session.TimeUpdated
}

type pendingTool struct {
	partIndex int
	tool      string
	callID    string
	input     map[string]any
	title     string
	started   int64
}

func readTranscript(ctx context.Context, file *os.File, snapshot *db.HistorySnapshot) error {
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), maxRecord)
	seen := make(map[uint64]bool)
	var pending []pendingTool
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		step, err := parseStep(scanner.Bytes())
		if err != nil {
			return err
		}
		if seen[*step.Index] {
			return indexError(errors.New("duplicate native transcript step"))
		}
		seen[*step.Index] = true
		if step.Type == "GENERIC" && step.Source == "MODEL" && len(pending) > 0 {
			if err := applyToolResult(snapshot, pending[0], step); err != nil {
				return err
			}
			pending = pending[1:]
			continue
		}
		pending, err = appendStep(snapshot, step)
		if err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return indexError(err)
	}
	return nil
}

func appendStep(out *db.HistorySnapshot, step transcriptStep) ([]pendingTool, error) {
	if step.At.IsZero() {
		return nil, nil
	}
	created := step.At.UnixMilli()
	if out.Session.TimeCreated == 0 || created < out.Session.TimeCreated {
		out.Session.TimeCreated = created
	}
	message, parts, pending, err := stepProjection(out.Session.ID, step)
	if err != nil || message == nil {
		return nil, err
	}
	baseIdx := len(out.Parts)
	for i := range pending {
		pending[i].partIndex += baseIdx
	}
	out.Messages = append(out.Messages, *message)
	out.Parts = append(out.Parts, parts...)
	return pending, nil
}

// stepMessage projects one transcript step, returning nil for steps that do
// not start a user or assistant message.
func stepMessage(sessionID string, step transcriptStep) (*db.Message, []db.Part, error) {
	msg, parts, _, err := stepProjection(sessionID, step)
	return msg, parts, err
}

func stepProjection(sessionID string, step transcriptStep) (*db.Message, []db.Part, []pendingTool, error) {
	if step.At.IsZero() {
		return nil, nil, nil, nil
	}
	created := step.At.UnixMilli()
	data := db.MessageData{Time: &db.TimeInfo{Created: created}}
	text := step.Content
	id := fmt.Sprintf("%s:step:%d", sessionID, *step.Index)
	var parts []db.Part
	var pending []pendingTool

	switch {
	case step.Type == "USER_INPUT" && step.Source == "USER_EXPLICIT":
		data.Role = "user"
		if body, ok := strings.CutPrefix(text, "<USER_REQUEST>\n"); ok {
			end := strings.LastIndex(body, "\n</USER_REQUEST>")
			if end < 0 {
				return nil, nil, nil, indexError(errors.New("unclosed native user request"))
			}
			text = body[:end]
		}
		if text == "" {
			return nil, nil, nil, nil
		}
		part, err := json.Marshal(map[string]string{"type": "text", "text": text})
		if err != nil {
			return nil, nil, nil, err
		}
		parts = append(parts, db.Part{ID: id + ":text", MessageID: id, SessionID: sessionID, TimeCreated: created, Data: part})

	case step.Type == "PLANNER_RESPONSE" && step.Source == "MODEL":
		data.Role, data.ModelID = "assistant", step.Model
		if step.Status == "DONE" {
			data.Time.Completed = created
			data.Finish = "stop"
		}
		if thinking := strings.TrimSpace(step.Thinking); thinking != "" {
			part, err := json.Marshal(map[string]any{"type": "reasoning", "text": thinking, "time": map[string]any{"start": created, "end": created}})
			if err != nil {
				return nil, nil, nil, err
			}
			parts = append(parts, db.Part{ID: id + ":reasoning", MessageID: id, SessionID: sessionID, TimeCreated: created, Data: part})
		}
		for k, tc := range step.ToolCalls {
			toolName, input, title := normalizeToolCall(tc)
			callID := fmt.Sprintf("%s:tool:%d", id, k)
			partData, err := marshalToolPart(toolName, callID, input, title, "running", "", "", created, 0)
			if err != nil {
				return nil, nil, nil, err
			}
			pending = append(pending, pendingTool{
				partIndex: len(parts),
				tool:      toolName,
				callID:    callID,
				input:     input,
				title:     title,
				started:   created,
			})
			parts = append(parts, db.Part{ID: callID, MessageID: id, SessionID: sessionID, TimeCreated: created, Data: partData})
		}
		if text != "" {
			part, err := json.Marshal(map[string]string{"type": "text", "text": text})
			if err != nil {
				return nil, nil, nil, err
			}
			parts = append(parts, db.Part{ID: id + ":text", MessageID: id, SessionID: sessionID, TimeCreated: created, Data: part})
		}
	default:
		return nil, nil, nil, nil
	}

	if len(parts) == 0 {
		return nil, nil, nil, nil
	}
	message, err := json.Marshal(data)
	if err != nil {
		return nil, nil, nil, err
	}
	return &db.Message{ID: id, SessionID: sessionID, TimeCreated: created, Data: message}, parts, pending, nil
}

func applyToolResult(out *db.HistorySnapshot, p pendingTool, step transcriptStep) error {
	output := stripToolTimestamps(step.Content)
	end := step.At.UnixMilli()
	status := "running"
	errMsg := ""
	switch step.Status {
	case "DONE":
		status = "completed"
	case "ERROR":
		status = "error"
		errMsg = step.Error
		if errMsg == "" {
			errMsg = output
		}
	}
	data, err := marshalToolPart(p.tool, p.callID, p.input, p.title, status, output, errMsg, p.started, end)
	if err != nil {
		return err
	}
	out.Parts[p.partIndex].Data = data
	return nil
}

func marshalToolPart(tool, callID string, input map[string]any, title, status, output, errMsg string, start, end int64) (json.RawMessage, error) {
	timeInfo := map[string]any{"start": start}
	metadata := map[string]any{}
	state := map[string]any{
		"status":   status,
		"input":    input,
		"title":    title,
		"metadata": metadata,
		"time":     timeInfo,
	}
	switch status {
	case "completed":
		state["output"] = output
		metadata["output"] = output
		if end > 0 {
			timeInfo["end"] = end
		}
	case "error":
		state["error"] = errMsg
		if end > 0 {
			timeInfo["end"] = end
		}
	}
	return json.Marshal(map[string]any{
		"type":   "tool",
		"tool":   tool,
		"callID": callID,
		"state":  state,
	})
}

func normalizeToolCall(tc transcriptToolCall) (string, map[string]any, string) {
	decoded := make(map[string]any, len(tc.Args))
	for k, v := range tc.Args {
		decoded[k] = decodeArgValue(v)
	}
	switch tc.Name {
	case "read_file":
		if p, ok := decoded["Path"]; ok {
			decoded["filePath"] = p
		}
		if s, ok := decoded["StartLine"]; ok {
			decoded["offset"] = s
		}
		title, _ := decoded["filePath"].(string)
		return "read", decoded, title
	case "run_command":
		if cmd, ok := decoded["CommandLine"]; ok {
			decoded["command"] = cmd
		}
		title, _ := decoded["toolSummary"].(string)
		if title != "" {
			decoded["description"] = title
		}
		return "bash", decoded, title
	case "edit_file":
		if p, ok := decoded["Path"]; ok {
			decoded["filePath"] = p
		}
		if t, ok := decoded["Target"]; ok {
			decoded["oldString"] = t
		}
		if r, ok := decoded["Replacement"]; ok {
			decoded["newString"] = r
		}
		title, _ := decoded["filePath"].(string)
		return "edit", decoded, title
	case "write_file":
		if p, ok := decoded["Path"]; ok {
			decoded["filePath"] = p
		}
		if c, ok := decoded["Content"]; ok {
			decoded["content"] = c
		}
		title, _ := decoded["filePath"].(string)
		return "write", decoded, title
	case "search_web":
		title, _ := decoded["query"].(string)
		return "websearch", decoded, title
	default:
		name := tc.Name
		if name == "" {
			name = "tool"
		}
		return name, decoded, ""
	}
}

func decodeArgValue(v any) any {
	s, ok := v.(string)
	if !ok || len(s) == 0 {
		return v
	}
	var decoded any
	if err := json.Unmarshal([]byte(s), &decoded); err == nil {
		return decoded
	}
	return v
}

func stripToolTimestamps(content string) string {
	rest := content
	if strings.HasPrefix(rest, "Created At: ") {
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
	}
	if strings.HasPrefix(rest, "Completed At: ") {
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
	}
	return rest
}

func parseStep(line []byte) (transcriptStep, error) {
	var step transcriptStep
	if err := json.Unmarshal(line, &step); err != nil || step.Index == nil {
		return step, indexError(errors.New("invalid native transcript record"))
	}
	return step, nil
}
