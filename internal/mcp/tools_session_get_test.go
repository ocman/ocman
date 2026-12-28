package mcp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcptest"
	"github.com/ocman/ocman/internal/db"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

type gotTool struct {
	Name, Title, Status, Error string
	Input, Output              any
	Files                      []string
	OutputExpired              bool `json:"output_expired"`
}

type gotMessage struct {
	ID, Role, Model, Text, Error string
	Tools                        []gotTool
	Files                        []string
	ToolsOmitted                 int `json:"tools_omitted"`
	FilesOmitted                 int `json:"files_omitted"`
	Handoff, Truncated           bool
}

type gotSession struct {
	ID, URL, Title, Directory, Status, Model, Notice, Note string
	Creator                                                *db.SessionCreator
	NeedsUser                                              bool                        `json:"needs_user"`
	Pending                                                []internalmcp.PendingPrompt `json:"pending"`
	PendingTruncated                                       bool                        `json:"pending_truncated"`
	Subagents                                              *struct {
		Total, Running, Omitted int
		Sessions                []struct{ ID, Title, Status string }
	}
	TotalMessages     int
	Messages          []gotMessage
	Message           gotMessage
	MessagesOmitted   int  `json:"messages_omitted"`
	HistoryIncomplete bool `json:"history_incomplete"`
	MessagesOlder     int  `json:"messages_older"`
	Warnings          []string
	WarningsOmitted   int `json:"warnings_omitted"`
	Truncated         bool
}

func rawJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type fakeSessionDetail struct {
	fakeSessionService
	detail  *platforms.SessionDetail
	pending internalmcp.PendingPrompts
	limit   int
}

func (f *fakeSessionDetail) GetSession(_ context.Context, _, _ string, limit int) (*platforms.SessionDetail, error) {
	f.limit = limit
	return f.detail, nil
}

func (f *fakeSessionDetail) SessionPrompts(context.Context, string, string) (internalmcp.PendingPrompts, error) {
	return f.pending, nil
}

func detailServer(t *testing.T, svc *fakeSessionDetail) *mcptest.Server {
	t.Helper()
	srv, err := mcptest.NewServer(t, internalmcp.ServerTools(internalmcp.Deps{SessionService: svc})...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return srv
}

type detailBuilder struct {
	t      *testing.T
	detail *platforms.SessionDetail
}

func newDetail(t *testing.T) *detailBuilder {
	return &detailBuilder{t, &platforms.SessionDetail{Session: &db.Session{ID: "root", Platform: "opencode", Title: "Review", Directory: "/repo", Status: db.StatusDone}}}
}

func (b *detailBuilder) message(id, role string, parts ...map[string]any) *detailBuilder {
	data := map[string]any{"role": role, "tokens": map[string]any{"input": 12345}}
	if role == "assistant" {
		data["providerID"], data["modelID"] = "openai", "gpt"
	}
	b.detail.Messages = append(b.detail.Messages, db.Message{ID: id, SessionID: "root", TimeCreated: int64(len(b.detail.Messages) + 1), Data: rawJSON(b.t, data)})
	for i, part := range parts {
		b.detail.Parts = append(b.detail.Parts, db.Part{ID: fmt.Sprint(id, i), MessageID: id, Data: rawJSON(b.t, part)})
	}
	b.detail.TotalMessages = len(b.detail.Messages)
	return b
}

func textPart(text string) map[string]any { return map[string]any{"type": "text", "text": text} }

// bashPart stores output twice, as OpenCode and Claude sessions do.
func bashPart(title, output string) map[string]any {
	return map[string]any{"type": "tool", "tool": "bash", "state": map[string]any{
		"status": "completed", "title": title, "input": map[string]any{"command": "make"},
		"output": output, "metadata": map[string]any{"output": output},
	}}
}

func callGet(t *testing.T, svc *fakeSessionDetail, args map[string]any) (gotSession, string) {
	t.Helper()
	args["action"], args["session_id"] = "get", "root"
	srv := detailServer(t, svc)
	result := testutil.CallTool(t, srv, "sessions", args)
	text := testutil.ResultText(result)
	if result.IsError {
		t.Fatalf("get %v: %s", args, text)
	}
	var got gotSession
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	return got, text
}

func TestGetSessionCompactByDefault(t *testing.T) {
	b := newDetail(t).
		message("m1", "user", textPart("Fix the bug"), map[string]any{"type": "text", "text": "hidden context", "synthetic": true},
			map[string]any{"type": "file", "filename": "shot.png", "mime": "image/png", "url": "data:image/png;base64,AAAA"}).
		message("m2", "assistant", map[string]any{"type": "reasoning", "text": "secret thought"}, bashPart("Run tests", "tool output"),
			// One mistyped field must not hide the call.
			map[string]any{"type": "tool", "tool": "read", "state": map[string]any{"status": "error", "input": "not an object"}}).
		message("m3", "assistant", textPart("First part."), textPart("All done."))
	b.detail.Messages[0].Handoff = true
	b.detail.Creator = &db.SessionCreator{Platform: "opencode", SessionID: "maker", CreatedAt: 7}
	b.detail.Session.Notice = &db.SessionNotice{Message: "Retrying"}
	b.detail.SessionTree = []db.Session{
		{ID: "parent", Status: db.StatusBusy}, {ID: "root", ParentID: "parent"}, {ID: "sibling", ParentID: "parent"},
		{ID: "old", ParentID: "root", Title: "Old", Status: db.StatusDone, TimeUpdated: 9}, {ID: "nested", ParentID: "old", Title: "Nested", Status: db.StatusBusy, TimeUpdated: 1},
	}
	svc := &fakeSessionDetail{detail: b.detail, pending: internalmcp.PendingPrompts{NeedsUser: true, Pending: []internalmcp.PendingPrompt{{Kind: "permission", Permission: "bash"}}}}
	got, text := callGet(t, svc, map[string]any{})

	if got.ID != "root" || got.Title != "Review" || got.Directory != "/repo" || got.Status != "done" || got.URL == "" || got.Model != "openai/gpt" ||
		got.Creator == nil || got.Creator.SessionID != "maker" || got.Notice != "Retrying" || !got.NeedsUser || len(got.Pending) != 1 || got.TotalMessages != 3 || got.Truncated || got.Note != "" {
		t.Fatalf("session = %s", text)
	}
	if s := got.Subagents; s == nil || s.Total != 2 || s.Running != 1 || len(s.Sessions) != 2 || s.Sessions[0].ID != "nested" {
		t.Fatalf("subagents = %+v", s)
	}
	if len(got.Messages) != 3 || got.Messages[0].Text != "Fix the bug" || !got.Messages[0].Handoff || got.Messages[0].Model != "" || got.Messages[0].Files[0] != "shot.png (image/png)" {
		t.Fatalf("messages = %+v", got.Messages)
	}
	if tools := got.Messages[1].Tools; len(tools) != 2 || tools[0].Name != "bash" || tools[0].Title != "Run tests" || tools[0].Status != "completed" || tools[1].Name != "read" || tools[1].Status != "error" {
		t.Fatalf("tools = %+v", tools)
	}
	if got.Messages[2].Text != "First part.\n\nAll done." {
		t.Fatalf("reply = %q", got.Messages[2].Text)
	}
	for _, hidden := range []string{"hidden context", "secret thought", "tool output", "command", "base64", "tokens", "sessionTree", `"parts"`} {
		if strings.Contains(text, hidden) {
			t.Errorf("default output contains %q", hidden)
		}
	}
}

func TestGetSessionReportsFailures(t *testing.T) {
	b := newDetail(t).message("m1", "user", map[string]any{"type": "turn-failure", "text": "Provider rejected the key"})
	for i, failure := range []any{map[string]any{"name": "APIError", "data": map[string]any{"message": "Limit reached"}}, map[string]any{"name": "Aborted"}, "plain", nil} {
		b.detail.Messages = append(b.detail.Messages, db.Message{ID: fmt.Sprint("e", i), Data: rawJSON(t, map[string]any{"role": "assistant", "error": failure})})
	}
	got, _ := callGet(t, &fakeSessionDetail{detail: b.detail}, map[string]any{})
	for i, want := range []string{"Provider rejected the key", "Limit reached", "Aborted", `"plain"`, ""} {
		if got.Messages[i].Error != want {
			t.Errorf("message %d error = %q, want %q", i, got.Messages[i].Error, want)
		}
	}
}

// Three messages of real sessions took about 400,000 characters: tool output
// is stored twice, images are inline and titles can hold whole commands.
func TestGetSessionBoundsDefaultResponse(t *testing.T) {
	const limit = 45_000
	huge := strings.Repeat("<output>\n", 30_000)
	b := newDetail(t)
	b.detail.Session.Title = huge
	for i := range 100 {
		if i == 60 {
			b.message("reply", "assistant", textPart(huge), textPart("Conclusion. "+huge))
		}
		tools := []map[string]any{textPart(huge)}
		for range 12 {
			part := bashPart(huge[:2_000], huge[:20_000])
			part["state"].(map[string]any)["attachments"] = []any{map[string]any{"mime": "image/png", "url": "data:" + huge[:10_000]}}
			tools = append(tools, part)
		}
		for range 7 {
			tools = append(tools, map[string]any{"type": "file", "filename": huge[:1000]})
		}
		b.message(fmt.Sprint("m", i), []string{"user", "user", "tool"}[i%3], tools...)
		b.detail.SessionTree = append(b.detail.SessionTree, db.Session{ID: fmt.Sprint("child", i), ParentID: "root", Title: huge, Status: db.StatusDone})
	}
	texts := make([]string, 10)
	for i := range texts {
		texts[i] = strings.Repeat("<", 500)
	}
	question := internalmcp.PendingQuestion{Header: texts[0], Question: texts[0], Options: texts}
	prompt := internalmcp.PendingPrompt{Kind: "question", Permission: texts[0], Patterns: texts}
	for range 10 {
		prompt.Questions = append(prompt.Questions, question)
	}
	pending := internalmcp.PendingPrompts{NeedsUser: true}
	for range 10 {
		pending.Pending = append(pending.Pending, prompt)
	}
	svc := &fakeSessionDetail{detail: b.detail, pending: pending}
	got, text := callGet(t, svc, map[string]any{"message_limit": 100})
	if len(text) > limit {
		t.Fatalf("default response is %d bytes, want at most %d", len(text), limit)
	}
	if !got.Truncated || !strings.Contains(got.Note, "message_id") || got.MessagesOmitted != 101-len(got.Messages) || !got.NeedsUser || !got.PendingTruncated || len(got.Pending) == 0 ||
		got.Subagents.Total != 100 || got.Subagents.Omitted != 90 {
		t.Fatalf("omissions are not reported: %s", text[:2000])
	}
	// The latest reply survives although newer messages could fill the budget.
	reply, last := got.Messages[0], got.Messages[len(got.Messages)-1]
	if reply.ID != "reply" || !reply.Truncated || !strings.HasPrefix(reply.Text, "[270000 earlier characters omitted]\n\nConclusion. <output>") || !strings.HasSuffix(reply.Text, " more characters]") {
		t.Fatalf("reply = %s: %.80q", reply.ID, reply.Text)
	}
	if last.ID != "m99" || !last.Truncated || len(last.Tools) != 10 || last.ToolsOmitted != 2 || len(last.Files) != 5 || last.FilesOmitted != 2 {
		t.Fatalf("last = %+v", last)
	}
	// The service's own prompts stay whole for other callers.
	if len(pending.Pending[0].Questions[0].Question) != 500 {
		t.Fatal("pending prompts were modified in place")
	}
	if none, _ := callGet(t, &fakeSessionDetail{detail: newDetail(t).detail}, map[string]any{"message_limit": 0}); none.Messages == nil || none.Truncated {
		t.Fatalf("empty session = %+v", none)
	}
}

func TestGetSessionDetailKeepsFullRecord(t *testing.T) {
	output := strings.Repeat("x", 100_000)
	b := newDetail(t).message("m1", "user", textPart("Hi")).message("m2", "assistant", bashPart("Run", output))
	svc := &fakeSessionDetail{detail: b.detail, pending: internalmcp.PendingPrompts{NeedsUser: true}}
	_, text := callGet(t, svc, map[string]any{"detail": true})
	var full struct {
		platforms.SessionDetail
		NeedsUser bool `json:"needs_user"`
		URL       string
	}
	if err := json.Unmarshal([]byte(text), &full); err != nil {
		t.Fatal(err)
	}
	if full.Session.ID != "root" || len(full.Messages) != 2 || len(full.Parts) != 2 || !full.NeedsUser || full.URL == "" || strings.Count(text, output) != 2 {
		t.Fatalf("detail = %.500s", text)
	}
	_, text = callGet(t, svc, map[string]any{"detail": true, "message_id": "m1"})
	if strings.Contains(text, output) || !strings.Contains(text, `"parts"`) || !strings.Contains(text, `"Hi"`) || len(b.detail.Messages) != 2 {
		t.Fatalf("detail of one message = %.500s", text)
	}
}

func TestGetSessionReadsOneMessage(t *testing.T) {
	output := strings.Repeat("o", 40_000)
	part := bashPart("Run", output)
	file := map[string]any{"filename": "a.png", "mime": "image/png", "url": "data:image/png;base64,AAAA"}
	part["state"].(map[string]any)["attachments"] = []any{file, file, file, file, file, file}
	b := newDetail(t).message("m1", "assistant", textPart("Checking"), bashPart("Run", output)).message("m2", "assistant", part)
	svc := &fakeSessionDetail{detail: b.detail}
	got, text := callGet(t, svc, map[string]any{"message_id": " m1 ", "message_limit": 1})
	if m := got.Message; svc.limit != 100 || m.ID != "m1" || m.Text != "Checking" || m.Tools[0].Output != output || m.Tools[0].Input.(map[string]any)["command"] != "make" || got.Truncated || strings.Count(text, output) != 1 {
		t.Fatalf("message = %.500s", text)
	}
	if got, text = callGet(t, svc, map[string]any{"message_id": "m2"}); len(got.Message.Tools[0].Files) != 6 || got.Message.Tools[0].Files[5] != "1 more file(s)" || !got.Truncated || strings.Contains(text, "base64") {
		t.Fatalf("attachments = %.500s", text)
	}

	// Small fields stay whole; only the largest are shortened.
	big := strings.Repeat("é\"", 100_000)
	parts := []map[string]any{textPart("Short")}
	for i := range 60 {
		tool := bashPart(fmt.Sprint("call ", i), "small")
		state := tool["state"].(map[string]any)
		switch i {
		case 57:
			state["output"] = big
		case 58:
			state["input"] = map[string]any{"content": big}
		case 59:
			state["output"], state["error"] = nil, big
		}
		parts = append(parts, tool)
	}
	svc.detail = newDetail(t).message("m1", "assistant", parts...).detail
	got, text = callGet(t, svc, map[string]any{"message_id": "m1"})
	tools := got.Message.Tools
	if len(text) > 70_000 || !got.Truncated || !got.Message.Truncated || !strings.Contains(got.Note, "detail true") || got.Message.ToolsOmitted != 10 || len(tools) != 50 || got.Message.Text != "Short" || tools[0].Output != "small" {
		t.Fatalf("bounded message is %d bytes: %.500s", len(text), text)
	}
	for _, cut := range []any{tools[47].Output, tools[48].Input, tools[49].Error} {
		if s, ok := cut.(string); !ok || !strings.HasSuffix(s, " more characters]") || len(s) < 10_000 {
			t.Fatalf("shortened field = %.80v", cut)
		}
	}
}

func TestGetSessionAlwaysKeepsNewestMessage(t *testing.T) {
	title := strings.Repeat("t", 1000)
	parts := func(text string) []map[string]any {
		out := []map[string]any{textPart(text)}
		for range 10 {
			out = append(out, bashPart(title, "ok"))
		}
		return out
	}
	b := newDetail(t).message("old", "user", textPart("Old")).message("reply", "assistant", parts(strings.Repeat("r", 17_000))...).message("newest", "user", parts(strings.Repeat("n", 3_000))...)
	got, text := callGet(t, &fakeSessionDetail{detail: b.detail}, map[string]any{})
	if n := len(got.Messages); n < 2 || got.Messages[n-1].ID != "newest" || got.Messages[n-2].ID != "reply" {
		t.Fatalf("messages = %.300s", text)
	}
}

func TestGetSessionMarksUnreadableContent(t *testing.T) {
	b := newDetail(t).message("m1", "assistant", map[string]any{"type": "tool", "tool": "read", "state": map[string]any{"status": "completed", "input": "plain text"}})
	retry := 5
	b.detail.HistoryRetryOffset = &retry
	svc := &fakeSessionDetail{detail: b.detail}
	if got, _ := callGet(t, svc, map[string]any{}); !got.HistoryIncomplete {
		t.Fatalf("unreadable history is not reported: %+v", got)
	}
	if got, _ := callGet(t, svc, map[string]any{"message_id": "m1"}); !got.Truncated || !got.Message.Truncated {
		t.Fatalf("unreadable input is not reported: %+v", got)
	}
}

func TestGetSessionListsBlockedSubagentsFirst(t *testing.T) {
	b := newDetail(t)
	for i := range 12 {
		b.detail.SessionTree = append(b.detail.SessionTree, db.Session{ID: fmt.Sprint("busy", i), ParentID: "root", Status: db.StatusBusy, TimeUpdated: 9})
	}
	b.detail.SessionTree = append(b.detail.SessionTree, db.Session{ID: "blocked", ParentID: "root", Status: db.StatusWaiting, PendingPermission: true})
	if got, _ := callGet(t, &fakeSessionDetail{detail: b.detail}, map[string]any{}); got.Subagents.Sessions[0].ID != "blocked" || got.Subagents.Running != 12 {
		t.Fatalf("subagents = %+v", got.Subagents)
	}
}

// Retention deletes the output of old tool calls. A failed command must not
// look as if it had printed nothing.
func TestGetSessionMarksExpiredToolOutput(t *testing.T) {
	b := newDetail(t).message("m1", "assistant", map[string]any{"type": "tool", "tool": "bash", "state": map[string]any{
		"status": "error", "input": map[string]any{"command": "make"}, "metadata": map[string]any{"ocmanOutputExpired": true},
	}}, bashPart("Run", "kept"))
	got, text := callGet(t, &fakeSessionDetail{detail: b.detail}, map[string]any{"message_id": "m1"})
	if tools := got.Message.Tools; !tools[0].OutputExpired || tools[1].OutputExpired || got.Truncated || !strings.Contains(got.Note, "30 days") || strings.Contains(got.Note, "detail true") {
		t.Fatalf("expired output = %s", text)
	}
}

func TestGetSessionReportsWarningsAndOlderMessages(t *testing.T) {
	b := newDetail(t).message("m1", "user", textPart("Hi"), map[string]any{"type": "text", "text": 4})
	b.detail.TotalMessages = 7
	for i := range 6 {
		b.detail.Warnings = append(b.detail.Warnings, platforms.SessionWarning{Kind: "k", Message: fmt.Sprint("Warning ", i)})
	}
	svc := &fakeSessionDetail{detail: b.detail}
	got, text := callGet(t, svc, map[string]any{})
	if len(got.Warnings) != 5 || got.WarningsOmitted != 1 || got.Warnings[0] != "Warning 0" || got.MessagesOlder != 6 || !got.Truncated || !got.Messages[0].Truncated {
		t.Fatalf("session = %s", text)
	}
	retry := 1
	b.detail.HistoryRetryOffset = &retry
	result := testutil.CallTool(t, detailServer(t, svc), "sessions", map[string]any{"action": "get", "session_id": "root", "message_id": "gone"})
	if text := testutil.ResultText(result); !result.IsError || !strings.Contains(text, "retry later") {
		t.Fatalf("unreadable message = %q", text)
	}
}

// An interrupted command can leave its output in the metadata only.
func TestGetSessionReadsOutputKeptInMetadata(t *testing.T) {
	big := strings.Repeat("o", 200_000)
	tool := func(state map[string]any) map[string]any {
		return map[string]any{"type": "tool", "tool": "bash", "state": state}
	}
	b := newDetail(t).message("m1", "assistant",
		tool(map[string]any{"status": "error", "error": "interrupted", "metadata": map[string]any{"output": "partial log"}}),
		tool(map[string]any{"status": "completed", "output": "", "metadata": map[string]any{"output": big}}),
		tool(map[string]any{"status": "completed", "output": "", "metadata": map[string]any{}}))
	got, text := callGet(t, &fakeSessionDetail{detail: b.detail}, map[string]any{"message_id": "m1"})
	tools := got.Message.Tools
	if tools[0].Output != "partial log" || tools[0].Error != "interrupted" || tools[2].Output != "" {
		t.Fatalf("tools = %.500s", text)
	}
	if cut, _ := tools[1].Output.(string); !strings.HasSuffix(cut, " more characters]") || !got.Truncated || len(text) > 70_000 {
		t.Fatalf("large metadata output is %d bytes: %.80q", len(text), cut)
	}
}

// Titles and file names count towards the size of one message too.
func TestGetSessionBoundsLabelsOfOneMessage(t *testing.T) {
	name := strings.Repeat("n", 400)
	files := make([]any, 6)
	for i := range files {
		files[i] = map[string]any{"filename": name, "mime": "image/png"}
	}
	var parts []map[string]any
	for range 50 {
		part := bashPart(name, strings.Repeat("o", 5_000))
		part["state"].(map[string]any)["attachments"] = files
		parts = append(parts, part)
	}
	got, text := callGet(t, &fakeSessionDetail{detail: newDetail(t).message("m1", "assistant", parts...).detail}, map[string]any{"message_id": "m1"})
	if len(text) > 70_000 || !got.Truncated || len(got.Message.Tools) != 50 {
		t.Fatalf("message is %d bytes", len(text))
	}
}

func TestGetSessionArgumentErrors(t *testing.T) {
	srv := detailServer(t, &fakeSessionDetail{detail: newDetail(t).detail})
	for want, args := range map[string]map[string]any{
		"detail must be a boolean":                                  {"detail": "yes"},
		"message_id must be a string":                               {"message_id": 4},
		"message not found among the session's latest 100 messages": {"message_id": "gone"},
	} {
		args["action"], args["session_id"] = "get", "root"
		if result := testutil.CallTool(t, srv, "sessions", args); !result.IsError || testutil.ResultText(result) != want {
			t.Errorf("%v: %q", args, testutil.ResultText(result))
		}
	}
}
