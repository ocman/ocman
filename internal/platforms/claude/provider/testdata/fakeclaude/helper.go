package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

// helper plays one tool-free run. Like the real CLI it lists tools in the init
// event unless both the built-in and the deny flag are given.
func helper(scenario, prompt string) {
	emit := func(v map[string]any) {
		data, _ := json.Marshal(v)
		fmt.Println(string(data))
	}
	pid := strconv.Itoa(os.Getpid())
	dir := os.Getenv("FAKE_CLAUDE_HELPER_DIR")
	cwd, _ := os.Getwd()
	record, _ := json.Marshal(map[string]any{"args": os.Args[1:], "prompt": prompt, "cwd": cwd})
	_ = os.WriteFile(filepath.Join(dir, pid), record, 0o600)

	tools := []string{"Bash", "Read"}
	if i := slices.Index(os.Args, "--tools"); i > 0 && os.Args[i+1] == "" {
		tools = []string{"mcp__files__read"}
		if j := slices.Index(os.Args, "--disallowedTools"); j > 0 && os.Args[j+1] == "*" {
			tools = []string{}
		}
	}
	if scenario == "unenforced" {
		tools = []string{"mcp__files__read"}
	}
	emit(map[string]any{"type": "system", "subtype": "hook_started"})
	switch scenario {
	case "no-init":
	case "no-tool-list":
		emit(map[string]any{"type": "system", "subtype": "init", "mcp_servers": []any{}})
	default:
		emit(map[string]any{"type": "system", "subtype": "init", "tools": tools, "mcp_servers": []any{}})
	}
	message := func(content ...map[string]any) {
		emit(map[string]any{"type": "assistant", "message": map[string]any{"id": "msg_1", "model": "claude-test", "content": content,
			"usage": map[string]any{"input_tokens": 11, "output_tokens": 3}}})
	}
	result := func(fields map[string]any) {
		fields["type"] = "result"
		fields["modelUsage"] = map[string]any{"claude-test": map[string]any{"inputTokens": 11, "outputTokens": 3, "cacheReadInputTokens": 5, "costUSD": 0.25}}
		emit(fields)
	}
	switch scenario {
	case "hangs":
		time.Sleep(time.Minute)
	case "fails":
		result(map[string]any{"subtype": "error_during_execution", "is_error": true, "errors": []string{"helper-failure-7f3a"}})
	case "fails-as-success":
		result(map[string]any{"subtype": "success", "is_error": true, "result": "API Error: helper-failure-7f3a"})
	case "crashes":
		fmt.Fprintln(os.Stderr, "helper-failure-7f3a")
		os.Exit(1)
	case "uses-tool":
		message(map[string]any{"type": "tool_use", "name": "Bash"})
		time.Sleep(time.Minute)
	case "leaves-child":
		// A child that outlives claude and keeps its stdout open.
		child := exec.Command("sleep", "30")
		child.Stdout = os.Stdout
		_ = child.Start()
		_ = os.WriteFile(filepath.Join(dir, "child"), []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		result(map[string]any{"subtype": "success", "is_error": false, "result": "helper-answer-7f3a"})
	default:
		message(map[string]any{"type": "text", "text": "helper-answer-7f3a"})
		result(map[string]any{"subtype": "success", "is_error": false, "result": "helper-answer-7f3a"})
	}
}
