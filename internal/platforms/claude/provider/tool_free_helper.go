package claudeprovider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/claude/launch"
)

// toolFreeProcs bounds side-question helpers machine-wide. They have their own
// slots: one may run for minutes and must not hold up a permission judge.
const toolFreeProcs = 4

// toolFreeArgs start a one-shot run with no tools, MCP servers, hooks or saved
// session. --tools "" removes the built-in tools only; the deny rule removes
// everything else before the model sees it. The init event proves the outcome.
var toolFreeArgs = []string{"-p", "--no-session-persistence", "--strict-mcp-config",
	"--tools", "", "--disallowedTools", "*", "--settings", `{"disableAllHooks":true}`,
	"--output-format", "stream-json", "--verbose"}

// ToolFreeHelper runs one side question with the machine's Claude login.
func ToolFreeHelper(ctx context.Context, slots, cli string, req platforms.ToolFreeHelperRequest) (*platforms.ToolFreeHelperResult, error) {
	return toolFreeHelper(ctx, slots, cli, req, nil, func(dir string) []string { return claudecli.Environment(nil, dir) })
}

// AccountToolFreeHelper pins the helper to a named account.
func AccountToolFreeHelper(ctx context.Context, slots, cli, config string, req platforms.ToolFreeHelperRequest) (*platforms.ToolFreeHelperResult, error) {
	return toolFreeHelper(ctx, slots, cli, req, []string{"--setting-sources", "user"}, func(dir string) []string { return claudecli.AccountEnvironment(config, dir) })
}

func toolFreeHelper(ctx context.Context, slots, cli string, req platforms.ToolFreeHelperRequest, extra []string, environment func(string) []string) (_ *platforms.ToolFreeHelperResult, err error) {
	release, err := waitSlot(ctx, slots, "aside", toolFreeProcs)
	if err != nil {
		return nil, err
	}
	keepSlot := false
	defer func() {
		if !keepSlot {
			release()
		}
	}()
	// A neutral directory: project settings, memory and hooks stay out, and an
	// @path in quoted data has no project file to resolve to.
	dir, err := os.MkdirTemp("", "ocman-aside-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	args := append([]string{}, toolFreeArgs...)
	args = append(args, extra...)
	if req.System != "" {
		args = append(args, "--system-prompt", req.System)
	}
	if req.Model != "" {
		args = append(args, "--model", strings.TrimPrefix(req.Model, "anthropic/"))
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, cli, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Dir = dir
	cmd.Env = environment(dir)
	cmd.Stdin = strings.NewReader(withoutMentions(req.Prompt))
	var stderr tailBuffer
	cmd.Stderr = &stderr
	// Let exec copy the output, not StdoutPipe: WaitDelay then also ends a run
	// whose child process keeps stdout open after claude itself exited.
	stdout, output := io.Pipe()
	cmd.Stdout = output
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	run, read := helperRun{}, make(chan error, 1)
	go func() {
		err := run.read(stdout)
		if err != nil {
			cancel() // stop at the first sign of a tool, before it can matter
		}
		_ = stdout.CloseWithError(err)
		read <- err
	}()
	waitErr := cmd.Wait()
	if !endGroup(cmd.Process.Pid) {
		// Something it started is still there: keep the slot and report it, so
		// the caller asks again later.
		keepSlot = true
		lingering.add(req.ID, cmd.Process.Pid, release)
		defer func() { err = errors.Join(err, platforms.ErrHelperNotCleaned) }()
	}
	_ = output.Close()
	readErr := <-read
	result := &platforms.ToolFreeHelperResult{Usage: run.usage()}
	switch {
	case errors.Is(readErr, platforms.ErrHelperToolAccess):
		return result, readErr
	case ctx.Err() != nil && readErr == nil:
		return result, ctx.Err()
	case run.result == nil && waitErr != nil:
		return result, fmt.Errorf("claude: %w: %s", waitErr, stderr.String())
	case readErr != nil:
		return result, readErr
	case run.result == nil:
		return result, errors.New("claude ended without an answer")
	case run.result.IsError || run.result.Subtype != "success":
		return result, errors.New(run.result.reason())
	case strings.TrimSpace(run.result.Result) == "":
		return result, errors.New("the model returned no answer")
	}
	result.Text = strings.TrimSpace(run.result.Result)
	return result, nil
}

// withoutMentions keeps the CLI from expanding @path in quoted data into a file
// read. The zero-width space leaves the text readable.
func withoutMentions(prompt string) string {
	return strings.ReplaceAll(prompt, "@", "@\u200b")
}

type tailBuffer struct{ data []byte }

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	if extra := len(b.data) - 2000; extra > 0 {
		b.data = b.data[extra:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string { return strings.TrimSpace(string(b.data)) }

type helperTokens struct {
	Input      int64 `json:"input_tokens"`
	Output     int64 `json:"output_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
}

type helperEvent struct {
	Type    string    `json:"type"`
	Subtype string    `json:"subtype"`
	Tools   *[]string `json:"tools"`
	Message struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Usage   helperTokens    `json:"usage"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	helperOutcome
}

type helperOutcome struct {
	Result     string   `json:"result"`
	IsError    bool     `json:"is_error"`
	Errors     []string `json:"errors"`
	ModelUsage map[string]struct {
		Input      int64   `json:"inputTokens"`
		Output     int64   `json:"outputTokens"`
		CacheRead  int64   `json:"cacheReadInputTokens"`
		CacheWrite int64   `json:"cacheCreationInputTokens"`
		Cost       float64 `json:"costUSD"`
	} `json:"modelUsage"`
}

type helperResult struct {
	helperOutcome
	Subtype string
}

func (r *helperResult) reason() string {
	if len(r.Errors) > 0 {
		return strings.Join(r.Errors, "; ")
	}
	if text := strings.TrimSpace(r.Result); text != "" {
		return text
	}
	return "claude failed: " + r.Subtype
}

type helperRun struct {
	ready    bool
	result   *helperResult
	messages map[string]platforms.HelperUsage // by API message ID, for a run that was stopped
}

// read follows the event stream. It fails closed: nothing counts until an init
// event lists zero tools, and any tool call ends the run.
func (r *helperRun) read(stdout io.Reader) error {
	lines := bufio.NewReader(stdout)
	for {
		line, err := lines.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			if eventErr := r.event(line); eventErr != nil {
				return eventErr
			}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (r *helperRun) event(line []byte) error {
	var e helperEvent
	if err := json.Unmarshal(line, &e); err != nil {
		return fmt.Errorf("unreadable claude output: %w", err)
	}
	switch e.Type {
	case "system":
		if e.Subtype != "init" {
			return nil
		}
		if e.Tools == nil || len(*e.Tools) > 0 {
			return platforms.ErrHelperToolAccess
		}
		r.ready = true
	case "assistant", "user":
		if e.Type == "assistant" && e.Message.ID != "" {
			if r.messages == nil {
				r.messages = map[string]platforms.HelperUsage{}
			}
			t := e.Message.Usage
			r.messages[e.Message.ID] = platforms.HelperUsage{Provider: "anthropic", Model: e.Message.Model,
				TokensInput: t.Input, TokensOutput: t.Output, TokensCacheRead: t.CacheRead, TokensCacheWrite: t.CacheWrite}
		}
		if !r.ready || usesTool(e.Message.Content) {
			return platforms.ErrHelperToolAccess
		}
	case "result":
		if !r.ready && !e.IsError {
			return platforms.ErrHelperToolAccess
		}
		r.result = &helperResult{helperOutcome: e.helperOutcome, Subtype: e.Subtype}
	}
	return nil
}

func usesTool(content json.RawMessage) bool {
	var blocks []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return false // plain text content
	}
	for _, block := range blocks {
		if strings.Contains(block.Type, "tool_use") || strings.Contains(block.Type, "tool_result") {
			return true
		}
	}
	return false
}

// usage prefers the final per-model totals, which include cost.
func (r *helperRun) usage() []platforms.HelperUsage {
	out := []platforms.HelperUsage{}
	if r.result != nil && len(r.result.ModelUsage) > 0 {
		for model, u := range r.result.ModelUsage {
			out = append(out, platforms.HelperUsage{Provider: "anthropic", Model: model, Cost: u.Cost,
				TokensInput: u.Input, TokensOutput: u.Output, TokensCacheRead: u.CacheRead, TokensCacheWrite: u.CacheWrite})
		}
		return out
	}
	for _, u := range r.messages {
		out = append(out, u)
	}
	return out
}
