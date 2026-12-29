package antigravityhistory_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/ocman/ocman/internal/platforms"
)

func TestReadsExternalConversationTranscript(t *testing.T) {
	root, conn := nativeIndex(t)
	const id = "bc587aa5-f234-4b1e-9d04-3a1f8c2b9e41"
	if _, err := conn.Exec(`INSERT INTO conversation_summaries VALUES
		(?, 'Terminal session', '', '2026-12-08 15:46:28.242751+00:00', '["file:///workspace"]', '', '2026-12-08 15:46:28+00:00')`, id); err != nil {
		t.Fatal(err)
	}
	r := openIndex(t, root)
	missing, err := r.HistorySnapshot(t.Context(), id)
	if err != nil || !missing.Partial || len(missing.Messages) != 0 {
		t.Fatalf("missing transcript = %+v, %v", missing, err)
	}
	version := func() string {
		t.Helper()
		entries, err := r.HistoryInventory(t.Context())
		if err != nil || len(entries) != 1 || entries[0].ID != id || entries[0].Version == "" {
			t.Fatalf("inventory = %+v, %v", entries, err)
		}
		return entries[0].Version
	}
	if got := version(); missing.Version != got {
		t.Fatalf("missing transcript snapshot version = %q, inventory = %q", missing.Version, got)
	}
	dir := filepath.Join(root, "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "transcript.jsonl")
	log := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-08T15:46:28Z","content":"<USER_REQUEST>\nSay OK.\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nprivate metadata\n</ADDITIONAL_METADATA>"}` + "\n" +
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-08T15:46:29Z","model":"gemini-test","input_tokens":10,"output_tokens":2,"content":"OK"}` + "\n"
	if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := r.HistorySnapshot(t.Context(), id)
	if err != nil || len(snapshot.Messages) != 2 || len(snapshot.Parts) != 2 || snapshot.Session.TimeCreated == 0 {
		t.Fatalf("snapshot = %+v, %v", snapshot, err)
	}
	if got := version(); snapshot.Version != got || got == missing.Version {
		t.Fatalf("new transcript snapshot version = %q, inventory = %q, missing = %q", snapshot.Version, got, missing.Version)
	}
	for i, want := range []string{"Say OK.", "OK"} {
		var part struct{ Type, Text string }
		if err := json.Unmarshal(snapshot.Parts[i].Data, &part); err != nil || part.Type != "text" || part.Text != want || snapshot.Parts[i].MessageID != snapshot.Messages[i].ID {
			t.Fatalf("part = %+v, %v", part, err)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(dir, "replacement")
	if err := os.WriteFile(replacement, []byte(strings.Replace(log, `"content":"OK"`, `"content":"NO"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	replaced := version()
	if replaced == snapshot.Version {
		t.Fatal("same-size, same-mtime replacement did not change inventory version")
	}
	if err := os.WriteFile(path, []byte(log+`{"step_index":2`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := version(); got == replaced {
		t.Fatal("transcript append did not change inventory version")
	}
	if damaged, err := r.HistorySnapshot(t.Context(), id); err == nil || damaged != nil {
		t.Fatalf("incomplete transcript = %+v, %v", damaged, err)
	}
	if got := string(snapshot.Messages[1].Data); !strings.Contains(got, `"role":"assistant"`) || !strings.Contains(got, `"modelID":"gemini-test"`) {
		t.Fatalf("assistant metadata = %s", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := version(); got != missing.Version {
		t.Fatalf("removed transcript inventory version = %q, want %q", got, missing.Version)
	}
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	if err := os.WriteFile(outside, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	if escaped, err := r.HistorySnapshot(t.Context(), id); escaped != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("read outside native root: %+v, %v", escaped, err)
	}
	if _, err := os.Stat(outside); errors.Is(err, os.ErrNotExist) {
		t.Fatal("external file was removed")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if snapshot, err := r.HistorySnapshot(t.Context(), id); snapshot != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("FIFO transcript snapshot = %+v, %v", snapshot, err)
	}
	if entries, err := r.HistoryInventory(t.Context()); entries != nil || !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("FIFO transcript inventory = %+v, %v", entries, err)
	}
}

func TestReadsThinkingAndToolSteps(t *testing.T) {
	root, conn := nativeIndex(t)
	const id = "bc587aa5-f234-4b1e-9d04-3a1f8c2b9e42"
	if _, err := conn.Exec(`INSERT INTO conversation_summaries VALUES
		(?, 'Tool session', '', '2026-12-11 14:55:14+00:00', '["file:///workspace"]', '', '2026-12-11 14:42:00+00:00')`, id); err != nil {
		t.Fatal(err)
	}
	r := openIndex(t, root)
	dir := filepath.Join(root, "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "transcript.jsonl")
	log := strings.Join([]string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-11T14:42:00Z","content":"<USER_REQUEST>\ninvestigate model picker\n</USER_REQUEST>"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-11T14:42:03Z","model":"gemini-test","thinking":"Checking files first.","tool_calls":[{"name":"read_file","args":{"Path":"\"/workspace/a.go\"","StartLine":"1"}},{"name":"run_command","args":{"CommandLine":"\"rg model\"","toolSummary":"\"Search models\""}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-11T14:42:04Z","content":"Created At: 2026-12-11T15:42:04+01:00\nCompleted At: 2026-12-11T15:42:04+01:00\npackage a"}`,
		`{"step_index":3,"source":"MODEL","type":"GENERIC","status":"ERROR","error":"exit status 1","created_at":"2026-12-11T14:42:05Z","content":"Created At: 2026-12-11T15:42:05+01:00\nCompleted At: 2026-12-11T15:42:05+01:00\nfailed"}`,
		`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-11T14:42:06Z","model":"gemini-test","tool_calls":[{"name":"custom_tool","args":{"flag":"true"}}]}`,
		`{"step_index":5,"source":"MODEL","type":"GENERIC","status":"RUNNING","created_at":"2026-12-11T14:42:07Z","content":""}`,
		`{"step_index":6,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-11T14:42:08Z","model":"gemini-test","thinking":"Done.","content":"Found it."}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := r.HistorySnapshot(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Messages) != 4 {
		t.Fatalf("messages = %d, want 4", len(snapshot.Messages))
	}
	if len(snapshot.Parts) != 7 {
		t.Fatalf("parts = %d, want 7", len(snapshot.Parts))
	}
	var p1 struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(snapshot.Parts[1].Data, &p1); err != nil || p1.Type != "reasoning" || p1.Text != "Checking files first." {
		t.Fatalf("reasoning part = %s, %v", snapshot.Parts[1].Data, err)
	}
	var readTool struct {
		Type  string `json:"type"`
		Tool  string `json:"tool"`
		State struct {
			Status string         `json:"status"`
			Input  map[string]any `json:"input"`
			Output string         `json:"output"`
		} `json:"state"`
	}
	if err := json.Unmarshal(snapshot.Parts[2].Data, &readTool); err != nil || readTool.Type != "tool" || readTool.Tool != "read" ||
		readTool.State.Status != "completed" || readTool.State.Input["filePath"] != "/workspace/a.go" || readTool.State.Output != "package a" {
		t.Fatalf("read tool part = %s, %v", snapshot.Parts[2].Data, err)
	}
	var bashTool struct {
		Tool  string `json:"tool"`
		State struct {
			Status string         `json:"status"`
			Title  string         `json:"title"`
			Input  map[string]any `json:"input"`
			Error  string         `json:"error"`
		} `json:"state"`
	}
	if err := json.Unmarshal(snapshot.Parts[3].Data, &bashTool); err != nil || bashTool.Tool != "bash" ||
		bashTool.State.Status != "error" || bashTool.State.Title != "Search models" || bashTool.State.Input["command"] != "rg model" || bashTool.State.Error != "exit status 1" {
		t.Fatalf("bash tool part = %s, %v", snapshot.Parts[3].Data, err)
	}
	var runningTool struct {
		Tool  string `json:"tool"`
		State struct {
			Status string         `json:"status"`
			Input  map[string]any `json:"input"`
		} `json:"state"`
	}
	if err := json.Unmarshal(snapshot.Parts[4].Data, &runningTool); err != nil || runningTool.Tool != "custom_tool" ||
		runningTool.State.Status != "running" || runningTool.State.Input["flag"] != true {
		t.Fatalf("running tool part = %s, %v", snapshot.Parts[4].Data, err)
	}
	var finalText struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(snapshot.Parts[6].Data, &finalText); err != nil || finalText.Type != "text" || finalText.Text != "Found it." || snapshot.Parts[6].ID != id+":step:6:text" {
		t.Fatalf("final text part = %s (id=%s), %v", snapshot.Parts[6].Data, snapshot.Parts[6].ID, err)
	}
	firstAt, err := r.FirstStepTime(t.Context(), id)
	if err != nil || firstAt != snapshot.Session.TimeCreated {
		t.Fatalf("FirstStepTime = %d, %v (want %d)", firstAt, err, snapshot.Session.TimeCreated)
	}
	if missingAt, err := r.FirstStepTime(t.Context(), "63fabe9b-8151-48fe-bd10-5d7fdcd78d2a"); err != nil || missingAt != 0 {
		t.Fatalf("missing FirstStepTime = %d, %v", missingAt, err)
	}
	if _, err := r.FirstStepTime(t.Context(), "not-a-uuid"); !errors.Is(err, platforms.ErrHistoryUnavailable) {
		t.Fatalf("invalid FirstStepTime = %v, want ErrHistoryUnavailable", err)
	}
}

func TestReadsUploadedUserImagesFromTranscript(t *testing.T) {
	root, conn := nativeIndex(t)
	const id = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
	if _, err := conn.Exec(`INSERT INTO conversation_summaries VALUES
		(?, 'Image session', '', '2026-12-29 20:31:46+00:00', '["file:///workspace"]', '', '2026-12-29 20:31:43+00:00')`, id); err != nil {
		t.Fatal(err)
	}
	logsDir := filepath.Join(root, "brain", id, ".system_generated", "logs")
	uploadDir := filepath.Join(root, "brain", id, ".user_uploaded")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(uploadDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pngBytes := []byte{0x89, 'P', 'N', 'G'}
	jpgBytes := []byte{0xff, 0xd8, 0xff}
	pngPath := filepath.Join(uploadDir, "uploaded_0.png")
	jpgPath := filepath.Join(uploadDir, "uploaded_1.jpg")
	if err := os.WriteFile(pngPath, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jpgPath, jpgBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.png")
	if err := os.WriteFile(outside, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkPath := filepath.Join(uploadDir, "link.png")
	if err := os.Symlink(outside, symlinkPath); err != nil {
		t.Fatal(err)
	}

	step0, _ := json.Marshal(map[string]any{
		"step_index": 0, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
		"created_at": "2026-12-29T20:31:43Z",
		"content":    "<USER_REQUEST>\nLook at these\n</USER_REQUEST>",
		"media": []map[string]string{
			{"mime_type": "image/png", "uri": pngPath},
			{"mime_type": "image/jpeg", "uri": jpgPath},
			{"mime_type": "image/png", "uri": symlinkPath},
			{"mime_type": "image/png", "uri": outside},
			{"mime_type": "image/png", "uri": filepath.Join(uploadDir, "missing.png")},
			{"mime_type": "application/pdf", "uri": pngPath},
		},
	})
	step1, _ := json.Marshal(map[string]any{
		"step_index": 1, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
		"created_at": "2026-12-29T20:31:46Z",
		"content":    "<USER_REQUEST>\n\n</USER_REQUEST>",
		"media":      []map[string]string{{"mime_type": "image/png", "uri": pngPath}},
	})
	if err := os.WriteFile(filepath.Join(logsDir, "transcript.jsonl"), append(append(step0, '\n'), append(step1, '\n')...), 0o600); err != nil {
		t.Fatal(err)
	}

	r := openIndex(t, root)
	snap, err := r.HistorySnapshot(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Messages) != 2 {
		t.Fatalf("messages = %d, want 2 (text+images and image-only)", len(snap.Messages))
	}
	if len(snap.Parts) != 4 {
		t.Fatalf("parts = %d, want 4 (text, image 0, image 1, image-only image 0): %+v", len(snap.Parts), snap.Parts)
	}
	type filePart struct{ Type, Mime, URL, Filename string }
	var p1, p2, p3 filePart
	if err := json.Unmarshal(snap.Parts[1].Data, &p1); err != nil || p1.Type != "file" || p1.Mime != "image/png" || p1.Filename != "uploaded_0.png" || !strings.HasPrefix(p1.URL, "data:image/png;base64,") {
		t.Fatalf("part 1 = %+v, %v", p1, err)
	}
	if err := json.Unmarshal(snap.Parts[2].Data, &p2); err != nil || p2.Type != "file" || p2.Mime != "image/jpeg" || p2.Filename != "uploaded_1.jpg" || !strings.HasPrefix(p2.URL, "data:image/jpeg;base64,") {
		t.Fatalf("part 2 = %+v, %v", p2, err)
	}
	if err := json.Unmarshal(snap.Parts[3].Data, &p3); err != nil || snap.Parts[3].ID != id+":step:1:image:0" || p3.Type != "file" || p3.Mime != "image/png" {
		t.Fatalf("part 3 = %+v (id=%s), %v", p3, snap.Parts[3].ID, err)
	}
	latest, err := r.LatestMessage(t.Context(), id)
	if err != nil || latest == nil || latest.ID != id+":step:1" {
		t.Fatalf("LatestMessage = %+v, %v", latest, err)
	}
}
