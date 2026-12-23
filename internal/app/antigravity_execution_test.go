package app

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/testutil"
)

const fakeAgySession = "3ac6298d-4c03-473b-9635-50784496b4d2"

func TestAntigravityManagedExecution(t *testing.T) {
	if os.Getenv("OCMAN_TEST_FAKE_AGY") == "1" {
		if err := runFakeAgy(os.Getenv("OCMAN_TEST_FAKE_AGY_ROOT")); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0) // keep the Go test runner's PASS line off the ACP channel
	}
	if runOcmanChild() {
		return
	}
	dir := testutil.ShortTempDir(t, "ag-")
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	bin, pids := filepath.Join(dir, "bin"), filepath.Join(dir, "pids")
	testutil.InstallProviderTmux(t, bin, pids)
	root := filepath.Join(dir, "antigravity", "native", "antigravity-cli")
	standalone, project := filepath.Join(dir, "standalone"), filepath.Join(dir, "project")
	for _, path := range []string{standalone, project} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	packageDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	testutil.WriteScript(t, filepath.Join(bin, "agy"), fmt.Sprintf(`#!/bin/sh
if [ "$#" = 1 ] && [ "$1" = --version ]; then
  echo "agy 9.9.9"
  exit 0
fi
if [ "$#" = 5 ] && [ "$1" = acp ] && [ "$2" = --gemini-dir ] && [ "$3" = %q ] && [ "$4" = --app-data-dir ] && [ "$5" = antigravity-cli ]; then
  [ "$PWD" = %q ] || exit 3
  cd %q || exit 4
  OCMAN_TEST_FAKE_AGY=1 OCMAN_TEST_FAKE_AGY_ROOT="$3/$5" exec %q -test.run=^TestAntigravityManagedExecution$
fi
echo "unexpected fake agy arguments: $*" >&2
exit 2
`, filepath.Dir(root), project, packageDir, exe))
	base, out, stop := startClaudeOcman(t, t.Name(), dir, "OCMAN_TEST_PLATFORMS=antigravity",
		"OCMAN_ANTIGRAVITY_DATA_DIR="+standalone, "OCMAN_STATE_DB="+filepath.Join(dir, "state.db"),
		"OCMAN_FAKE_PROVIDER_PID_DIR="+pids)
	t.Cleanup(func() {
		stop()
		if t.Failed() {
			t.Log(out.String())
			logs, _ := filepath.Glob(filepath.Join(pids, "*.log"))
			for _, log := range logs {
				data, _ := os.ReadFile(log)
				t.Logf("%s:\n%s", filepath.Base(log), data)
			}
		}
	})
	client := &http.Client{Timeout: 25 * time.Second}
	// The sidebar view is served while session data is still preparing, so it
	// cannot gate a start; the full list stays fenced until sessions are ready.
	eventually(t, "Antigravity session routes ready", func() bool {
		resp, err := client.Get(base + "/api/sessions")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	post := func(path string, body any, status int, result any) {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Post(base+path, "application/json", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			data, _ := io.ReadAll(resp.Body)
			t.Fatalf("POST %s = HTTP %d, want %d: %s", path, resp.StatusCode, status, data)
		}
		if result != nil {
			if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
				t.Fatal(err)
			}
		}
	}
	const first, second = "First managed prompt", "Follow-up after supervisor restart"
	var started struct {
		SessionID        string `json:"sessionId"`
		Platform         string `json:"platform"`
		FirstMessageSent bool   `json:"firstMessageSent"`
		Error            string `json:"firstMessageError"`
	}
	post("/api/sessions/start", map[string]any{"directory": project, "remoteId": "local", "platform": "antigravity",
		"worktree": false, "prompt": first, "send": map[string]any{"message": first}}, http.StatusOK, &started)
	if started.SessionID == "" || started.Platform != connectionID(t, base, "antigravity") || !started.FirstMessageSent || started.Error != "" {
		t.Fatalf("start = %+v", started)
	}
	path := base + "/api/session/" + started.SessionID
	readAutoApprove := func(enabled, overridden bool) {
		t.Helper()
		resp, err := client.Get(path + "/auto-approve")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result struct{ Enabled, Overridden bool }
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || resp.StatusCode != http.StatusOK || result.Enabled != enabled || result.Overridden != overridden {
			t.Fatalf("auto-approve = %+v, HTTP %d (%v); want enabled=%t overridden=%t", result, resp.StatusCode, err, enabled, overridden)
		}
	}
	readAutoApprove(false, false)
	post("/api/settings/auto-approve", map[string]bool{"enabled": true}, http.StatusNoContent, nil)
	readAutoApprove(true, false)
	waitRunningCount := func(want int) {
		t.Helper()
		eventually(t, fmt.Sprintf("Antigravity running count %d", want), func() bool {
			resp, err := client.Get(base + "/api/sessions?view=running-count")
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var result struct{ Count int }
			return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&result) == nil && result.Count == want
		})
	}
	finishTurn := func(n int, want ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, path+"/stream?platform="+started.Platform, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			data, _ := io.ReadAll(resp.Body)
			t.Fatalf("turn %d stream = HTTP %d: %s", n, resp.StatusCode, data)
		}
		scan := bufio.NewScanner(resp.Body)
		var recent []string
		readEvent := func(match func(string) bool) bool {
			for scan.Scan() {
				line := scan.Text()
				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				if len(recent) == 8 {
					recent = recent[1:]
				}
				recent = append(recent, line)
				if match(line) {
					return true
				}
			}
			return false
		}
		reply := want[len(want)-1]
		if !readEvent(func(line string) bool {
			// A cold subscription may receive the in-flight reply in its hello
			// if the upstream reconnected before this subscriber attached.
			return strings.Contains(line, reply) && (strings.Contains(line, `"part.upserted"`) ||
				strings.Contains(line, `"part.delta"`) || strings.Contains(line, `"stream.hello"`))
		}) {
			t.Fatalf("turn %d did not stream %q: %v\nRecent events:\n%s", n, reply, scan.Err(), strings.Join(recent, "\n"))
		}
		waitRunningCount(1)
		active, err := client.Get(path + "?platform=" + started.Platform)
		if err != nil {
			t.Fatal(err)
		}
		var running platforms.SessionDetail
		err = json.NewDecoder(active.Body).Decode(&running)
		active.Body.Close()
		if err != nil || running.Session == nil || running.Session.Status != db.StatusBusy {
			t.Errorf("turn %d still streaming, got session %+v, error %v", n, running.Session, err)
		}
		// Only now can the fake write its transcript and complete the prompt.
		if err := os.WriteFile(fakeAgyGate(root, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if !readEvent(func(line string) bool { return strings.Contains(line, `"history.committed"`) }) {
			t.Fatalf("turn %d history did not commit: %v\nRecent events:\n%s", n, scan.Err(), strings.Join(recent, "\n"))
		}
		var detail platforms.SessionDetail
		var texts []string
		eventually(t, fmt.Sprintf("turn %d settled", n), func() bool {
			resp, err := client.Get(path + "?platform=" + started.Platform)
			if err != nil {
				return false
			}
			defer resp.Body.Close()
			detail = platforms.SessionDetail{}
			if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&detail) != nil || detail.Session == nil {
				return false
			}
			texts = partTexts(detail)
			return detail.Session.Status == db.StatusDone && slices.Contains(texts, reply)
		})
		waitRunningCount(0)
		wantMessages := len(want)
		if n == 2 {
			// The history includes the synthetic approval notice in addition to
			// the four native text messages.
			wantMessages++
			texts = slices.DeleteFunc(texts, func(text string) bool { return text == "" })
		}
		if detail.Session.ID != started.SessionID || len(detail.Messages) != wantMessages || !slices.Equal(texts, want) {
			t.Fatalf("turn %d history = session %q, %d messages, %q, want %q", n, detail.Session.ID, len(detail.Messages), texts, want)
		}
	}
	finishTurn(1, first, "Antigravity reply 1")
	reviewer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"verdict\":\"safe\",\"reasoning\":\"Prints a test string.\"}"}}]}`)
	}))
	t.Cleanup(reviewer.Close)
	post("/api/settings/judge-endpoint", map[string]any{"format": "openai", "endpoint": reviewer.URL, "model": "fake-reviewer", "minSafeProbability": 0.99}, http.StatusOK, nil)
	post("/api/settings/judge-delay", map[string]int{"delayMs": 0}, http.StatusOK, nil)
	if id := waitSessionIdentity(t, base, "antigravity", fakeAgySession).ID; id != started.SessionID {
		t.Fatalf("native conversation mapped to %q, start returned %q", id, started.SessionID)
	}
	groups, err := filepath.Glob(filepath.Join(pids, "groups", "*.pid"))
	if err != nil || len(groups) != 1 {
		t.Fatalf("expected one fake tmux supervisor group, got %v (%v)", groups, err)
	}
	pid, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(groups[0]), ".pid"))
	if err != nil || pid <= 1 {
		t.Fatalf("invalid fake supervisor PID %d: %v", pid, err)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "fake tmux supervisor exited", func() bool {
		out, err := exec.Command("/bin/ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
		var exited *exec.ExitError
		return (errors.As(err, &exited) && exited.ExitCode() == 1) || strings.Contains(string(out), "Z")
	})
	post("/api/session/"+started.SessionID+"/message?platform="+started.Platform, map[string]string{"message": second}, http.StatusNoContent, nil)
	finishTurn(2, first, "Antigravity reply 1", second, "Antigravity reply 2")
	post("/api/session/"+started.SessionID+"/auto-approve", map[string]bool{"enabled": false}, http.StatusNoContent, nil)
	readAutoApprove(false, true)
	if id := waitSessionIdentity(t, base, "antigravity", fakeAgySession).ID; id != started.SessionID {
		t.Fatalf("native conversation mapped to %q after restart, want %q", id, started.SessionID)
	}
	if entries, err := os.ReadDir(standalone); err != nil || len(entries) != 0 {
		t.Fatalf("managed execution wrote to the standalone root: %v (%v)", entries, err)
	}
}

func openFakeAgySummaries(root string) (*sql.DB, error) {
	path := url.URL{Scheme: "file", Path: filepath.Join(root, "conversation_summaries.db")}
	return sql.Open("sqlite", path.String())
}

func fakeAgyGate(root string, turn int) string {
	return filepath.Join(root, fmt.Sprintf("release-%d", turn))
}

type fakeAgyStep struct {
	Index   int       `json:"step_index"`
	Type    string    `json:"type"`
	Source  string    `json:"source"`
	Status  string    `json:"status"`
	At      time.Time `json:"created_at"`
	Content string    `json:"content"`
}

// runFakeAgy models a fresh ACP connection. It cannot prompt until it receives
// session/new or resumes the original session from disk without ACP replay.
func runFakeAgy(root string) error {
	info, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("checking fake agy managed root: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("fake agy managed root %s is not a directory", root)
	}
	conn, err := openFakeAgySummaries(root)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.Exec(`CREATE TABLE IF NOT EXISTS conversation_summaries (
		conversation_id TEXT PRIMARY KEY, title TEXT NOT NULL, preview TEXT NOT NULL,
		last_modified_time DATETIME NOT NULL, workspace_uris TEXT NOT NULL,
		parent_conversation_id TEXT NOT NULL, last_user_input_time DATETIME NOT NULL
	)`); err != nil {
		return err
	}
	logPath := filepath.Join(root, "brain", fakeAgySession, ".system_generated", "logs", "transcript.jsonl")
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	chunk := func(text string) error {
		return enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
			"sessionId": fakeAgySession, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": text}},
		}})
	}
	var selected bool
	var steps []fakeAgyStep
	for {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Cwd       string `json:"cwd"`
				SessionID string `json:"sessionId"`
				Prompt    []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"prompt"`
			} `json:"params"`
		}
		if err := dec.Decode(&req); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		result := map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{
				"sessionCapabilities": map[string]any{"resume": struct{}{}},
			}}
		case "session/new":
			workspace := url.URL{Scheme: "file", Path: req.Params.Cwd}
			uris, _ := json.Marshal([]string{workspace.String()})
			now := time.Now().UTC().Format(time.RFC3339Nano)
			if _, err := conn.Exec(`INSERT INTO conversation_summaries VALUES (?, 'Managed Antigravity', '', ?, ?, '', ?)`,
				fakeAgySession, now, string(uris), now); err != nil {
				return fmt.Errorf("create native conversation: %w", err)
			}
			selected = true
			result["sessionId"] = fakeAgySession
		case "session/resume":
			if req.Params.SessionID != fakeAgySession {
				return fmt.Errorf("cannot resume unexpected conversation %q", req.Params.SessionID)
			}
			data, err := os.ReadFile(logPath)
			if err != nil {
				return err
			}
			rows := json.NewDecoder(bytes.NewReader(data))
			for {
				var step fakeAgyStep
				if err := rows.Decode(&step); err != nil {
					if errors.Is(err, io.EOF) {
						break
					}
					return err
				}
				steps = append(steps, step)
			}
			selected = true
		case "session/prompt":
			if !selected || req.Params.SessionID != fakeAgySession || len(req.Params.Prompt) != 1 || req.Params.Prompt[0].Type != "text" {
				return errors.New("prompt did not target the selected native conversation with one text block")
			}
			n := len(steps)/2 + 1
			if n == 2 {
				if err := enc.Encode(json.RawMessage(`{"jsonrpc":"2.0","id":"test-permission","method":"session/request_permission","params":{"sessionId":"` + fakeAgySession + `","toolCall":{"toolCallId":"tool","kind":"execute","rawInput":{"command":"echo test"}},"options":[{"kind":"allow_once","name":"Allow this time","optionId":"one"}]}}`)); err != nil {
					return err
				}
				var reply struct {
					ID     string
					Result struct {
						Outcome struct{ Outcome, OptionID string }
					}
				}
				if err := dec.Decode(&reply); err != nil {
					return fmt.Errorf("decode automatic permission reply: %w", err)
				}
				if reply.ID != "test-permission" || reply.Result.Outcome.Outcome != "selected" || reply.Result.Outcome.OptionID != "one" {
					return fmt.Errorf("unexpected automatic permission reply: %+v", reply)
				}
			}
			reply := fmt.Sprintf("Antigravity reply %d", n)
			if err := chunk(reply); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "fake agy emitted turn %d reply\n", n)
			for deadline := time.Now().Add(25 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if _, err := os.Stat(fakeAgyGate(root, n)); err == nil {
					break
				} else if !errors.Is(err, os.ErrNotExist) {
					return err
				}
				if time.Now().After(deadline) {
					return fmt.Errorf("turn %d never released", n)
				}
			}
			now := time.Now().UTC().Truncate(time.Millisecond)
			steps = append(steps,
				fakeAgyStep{Index: len(steps), Type: "USER_INPUT", Source: "USER_EXPLICIT", Status: "DONE", At: now.Add(-time.Millisecond), Content: req.Params.Prompt[0].Text},
				fakeAgyStep{Index: len(steps) + 1, Type: "PLANNER_RESPONSE", Source: "MODEL", Status: "DONE", At: now, Content: reply})
			if err := writeFakeAgyTranscript(logPath, steps); err != nil {
				return err
			}
			stamp := now.Format(time.RFC3339Nano)
			if _, err := conn.Exec(`UPDATE conversation_summaries SET last_modified_time = ?, last_user_input_time = ? WHERE conversation_id = ?`, stamp, stamp, fakeAgySession); err != nil {
				return err
			}
			result["stopReason"] = "end_turn"
		default:
			return fmt.Errorf("unexpected fake ACP method %q", req.Method)
		}
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
			return err
		}
	}
}

func writeFakeAgyTranscript(path string, steps []fakeAgyStep) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	var data bytes.Buffer
	enc := json.NewEncoder(&data)
	for _, step := range steps {
		if err := enc.Encode(step); err != nil {
			return err
		}
	}
	// Publish whole records; ingestion can read while the fake is writing.
	if err := os.WriteFile(path+".tmp", data.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
