package copilot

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
	"path/filepath"
	"strings"
	"syscall"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	acpbackend "github.com/ocman/ocman/internal/platforms/acp/backend"
	"github.com/ocman/ocman/internal/procgroup"
	"github.com/shirou/gopsutil/v4/process"
)

// helperVersion is the first Copilot CLI where an empty --available-tools
// removes every tool. Older ones ignore it and offer all of them.
var helperVersion = [3]int{1, 0, 115}

const (
	helperStopTimeout  = 3 * time.Second // to save the usage of a stopped run
	helperCleanTimeout = 30 * time.Second
	helperUsageFile    = "usage.json"
	helperProcessFile  = "process.json"
	helperSessionFile  = "session"       // the ID of the session Copilot saves
	helperStartSlack   = 2 * time.Second // precision of a process's start time
)

// helperArgs start one prompt without tools, custom instructions or automatic
// updates. Trusting the helper's own directory makes its settings count, which
// turn off the user's hooks. Neither the trust nor any other flag is saved.
var helperArgs = []string{"--no-auto-update", "--output-format", "json", "--available-tools=",
	"--no-custom-instructions", "--disable-builtin-mcps", "--no-ask-user", "--trust-folder",
	"--sync-session=off", "--usage-output-file", helperUsageFile, "--log-dir", "logs"}

// helperDir is where one helper runs. Its name is the helper's ID, which marks
// the session Copilot saves for it.
func (p *Platform) helperDir(id string) string { return filepath.Join(p.StateDir, "helpers", id) }

// isHelper reports whether a session directory belongs to a helper. It fits the
// helpers of every Ocman that shares this Copilot home.
func isHelper(ctx context.Context, root, id string) (bool, error) {
	cwd, err := workingDirectory(ctx, root, id)
	return helperName(cwd) != "", err
}

// helperName is the ID of the helper that runs in cwd, or empty.
func helperName(cwd string) string {
	name := filepath.Base(cwd)
	if _, ok := platforms.HelperIDSuffix(name); !ok {
		return ""
	}
	return name
}

// RunToolFreeHelper answers one question with a separate Copilot process.
func (p *Platform) RunToolFreeHelper(ctx context.Context, req platforms.ToolFreeHelperRequest) (_ *platforms.ToolFreeHelperResult, err error) {
	if _, ok := platforms.HelperIDSuffix(req.ID); !ok {
		return nil, errors.New("invalid helper ID")
	}
	version, err := nativeVersion(ctx, p.CLI)
	if err != nil {
		return nil, err
	}
	if !atLeast(version, helperVersion) {
		return nil, fmt.Errorf("%w: side questions need GitHub Copilot CLI 1.0.115 or newer", platforms.ErrUnsupported)
	}
	dir := p.helperDir(req.ID)
	settings := filepath.Join(dir, ".github", "copilot")
	if err := os.MkdirAll(settings, 0o700); err != nil {
		return nil, err
	}
	defer func() {
		clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), helperCleanTimeout)
		defer cancel()
		err = errors.Join(err, p.CleanToolFreeHelper(clean, req.ID))
	}()
	if err := os.WriteFile(filepath.Join(settings, "settings.json"), []byte(`{"disableAllHooks":true}`), 0o600); err != nil {
		return nil, err
	}
	return p.runHelper(ctx, dir, req)
}

func (p *Platform) runHelper(ctx context.Context, dir string, req platforms.ToolFreeHelperRequest) (*platforms.ToolFreeHelperResult, error) {
	args := append([]string{}, helperArgs...)
	if req.Model != "" {
		for _, option := range modelOptions(req.Model) {
			flag := "--model"
			if option.id == effortOptionID {
				flag = "--reasoning-effort"
			}
			args = append(args, flag, option.value)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.CLI, args...)
	cmd.Dir, cmd.Env = dir, childEnv(p.Root)
	// Copilot has no flag for a system prompt. On stdin the text stays out of the
	// process list, and Copilot runs no commands from it.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = helperStopTimeout
	// Let exec copy the output, not StdoutPipe: WaitDelay then also ends a run
	// whose child process keeps stdout open after copilot itself exited.
	stdout, output := io.Pipe()
	cmd.Stdout = output
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// Known before it gets the prompt, so that a crash of Ocman cannot leave a
	// helper with the conversation that nobody can stop.
	if err := recordHelper(dir, cmd.Process.Pid); err != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = output.Close() // nothing reads it, and Wait would wait for that
		_ = cmd.Wait()
		return nil, err
	}
	go func() {
		_, _ = io.WriteString(stdin, req.System+"\n\n"+withoutMentions(req.Prompt))
		_ = stdin.Close()
	}()
	run, read := helperRun{started: func(session string) error {
		return os.WriteFile(filepath.Join(dir, helperSessionFile), []byte(session), 0o600)
	}}, make(chan error, 1)
	go func() {
		err := run.read(stdout)
		if err != nil {
			cancel()
		}
		_, _ = io.Copy(io.Discard, stdout) // so that it can end properly
		read <- err
	}()
	waitErr := cmd.Wait()
	stopped := endGroup(cmd.Process.Pid)
	_ = output.Close()
	readErr := <-read
	result := &platforms.ToolFreeHelperResult{Usage: helperUsage(filepath.Join(dir, helperUsageFile))}
	switch {
	case !stopped:
		return result, platforms.ErrHelperNotCleaned
	case readErr != nil:
		return result, readErr
	case ctx.Err() != nil:
		return result, ctx.Err()
	case run.failure != "":
		return result, errors.New(run.failure)
	case waitErr != nil:
		return result, fmt.Errorf("copilot: %w", waitErr)
	case !run.ready:
		return result, platforms.ErrHelperToolAccess
	case !run.done:
		return result, errors.New("copilot ended without an answer")
	}
	result.Text = strings.TrimSpace(strings.Join(run.answer, "\n\n"))
	return result, nil
}

// helperProcess names the process of a run. The start time tells it from a later
// process with the same ID.
type helperProcess struct {
	PID     int   `json:"pid"`
	Started int64 `json:"started"` // Unix milliseconds
}

func startTime(pid int) (int64, error) {
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return 0, err
	}
	return p.CreateTime()
}

// recordHelper is a variable so that a test can make it fail.
var recordHelper = func(dir string, pid int) error {
	started, err := startTime(pid)
	if err != nil {
		return err
	}
	data, err := json.Marshal(helperProcess{PID: pid, Started: started})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, helperProcessFile), data, 0o600)
}

// stopHelper ends a helper that outlived the Ocman that started it, and reports
// whether nothing of it runs.
func stopHelper(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, helperProcessFile))
	if err != nil {
		return os.IsNotExist(err)
	}
	var h helperProcess
	if json.Unmarshal(data, &h) != nil || h.PID <= 1 {
		return true // never got a prompt
	}
	started, err := startTime(h.PID)
	if err != nil || max(started-h.Started, h.Started-started) > helperStartSlack.Milliseconds() {
		return true
	}
	if group, err := syscall.Getpgid(h.PID); err != nil || group != h.PID {
		return true
	}
	return endGroup(h.PID)
}

// withoutMentions keeps Copilot from looking up an @path in quoted data. The
// zero-width space leaves the text readable.
func withoutMentions(prompt string) string { return strings.ReplaceAll(prompt, "@", "@\u200b") }

// endGroup kills what is left of a process group whose leader exited and
// reports whether all of it stopped.
func endGroup(group int) bool {
	for deadline := time.Now().Add(helperStopTimeout); ; time.Sleep(20 * time.Millisecond) {
		if errors.Is(syscall.Kill(-group, syscall.SIGKILL), syscall.ESRCH) {
			return true
		}
		if running, err := procgroup.Running(group); err == nil && !running {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}

type helperRun struct {
	started     func(session string) error
	ready, done bool
	answer      []string
	failure     string
}

// read follows the event stream. It fails closed: nothing counts until Copilot
// names a version that removes every tool, and any tool call ends the run.
func (r *helperRun) read(stdout io.Reader) error {
	lines := bufio.NewReader(stdout)
	for {
		line, err := lines.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			if eventErr := r.event(line); eventErr != nil {
				return eventErr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (r *helperRun) event(line []byte) error {
	var e struct {
		Type string `json:"type"`
		Data struct {
			SessionID    string            `json:"sessionId"`
			Version      string            `json:"copilotVersion"`
			Content      string            `json:"content"`
			ToolRequests []json.RawMessage `json:"toolRequests"`
			Message      string            `json:"message"`
		} `json:"data"`
	}
	if err := json.Unmarshal(line, &e); err != nil {
		return fmt.Errorf("unreadable copilot output: %w", err)
	}
	switch {
	case e.Type == "session.start":
		if r.started != nil {
			if err := r.started(e.Data.SessionID); err != nil {
				return err
			}
		}
		version := versionPattern.FindStringSubmatch(e.Data.Version)
		if version == nil || !atLeast(version[1:], helperVersion) {
			return platforms.ErrHelperToolAccess
		}
		r.ready = true
	case strings.HasPrefix(e.Type, "tool."), strings.HasPrefix(e.Type, "assistant.tool"), strings.HasPrefix(e.Type, "subagent."), len(e.Data.ToolRequests) != 0:
		return platforms.ErrHelperToolAccess
	case strings.HasPrefix(e.Type, "assistant.") && !r.ready:
		return platforms.ErrHelperToolAccess
	case e.Type == "assistant.message" && strings.TrimSpace(e.Data.Content) != "":
		r.answer = append(r.answer, e.Data.Content)
	case e.Type == "session.error":
		r.failure = e.Data.Message
	case e.Type == "result":
		r.done = true
	}
	return nil
}

// helperUsage reads what a run used. Copilot bills in credits, so there is no
// cost. Its input tokens include the ones read from the cache.
func helperUsage(path string) (out []platforms.HelperUsage) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var usage struct {
		Models map[string]struct {
			Usage struct {
				Input      int64 `json:"inputTokens"`
				Output     int64 `json:"outputTokens"`
				CacheRead  int64 `json:"cacheReadTokens"`
				CacheWrite int64 `json:"cacheWriteTokens"`
			} `json:"usage"`
		} `json:"modelMetrics"`
	}
	if json.Unmarshal(data, &usage) != nil {
		return nil
	}
	for model, m := range usage.Models {
		out = append(out, platforms.HelperUsage{Provider: ID, Model: model, TokensInput: max(0, m.Usage.Input-m.Usage.CacheRead),
			TokensOutput: m.Usage.Output, TokensCacheRead: m.Usage.CacheRead, TokensCacheWrite: m.Usage.CacheWrite})
	}
	return out
}

// CleanToolFreeHelper lets Copilot delete the helper's session, because only
// that also removes the conversation from Copilot's search index. The helper's
// directory goes last, so without one there is nothing left to remove.
func (p *Platform) CleanToolFreeHelper(ctx context.Context, id string) error {
	if _, ok := platforms.HelperIDSuffix(id); !ok {
		return errors.New("invalid helper ID")
	}
	dir := p.helperDir(id)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	if !stopHelper(dir) {
		return platforms.ErrHelperNotCleaned
	}
	if err := p.deleteHelperSessions(ctx, dir, id); err != nil {
		return fmt.Errorf("%w: %w", platforms.ErrHelperNotCleaned, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("%w: %w", platforms.ErrHelperNotCleaned, err)
	}
	return nil
}

func (p *Platform) deleteHelperSessions(ctx context.Context, dir, id string) error {
	dirs, err := os.ReadDir(sessionsDir(p.Root))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	saved, err := os.ReadFile(filepath.Join(dir, helperSessionFile))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	session := string(saved) // empty when the run stopped before Copilot named it
	physical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	var unknown []error
	for _, d := range dirs {
		if !d.IsDir() || !acpbackend.ValidID(d.Name()) {
			continue
		}
		if d.Name() != session {
			cwd, err := workingDirectory(ctx, p.Root, d.Name())
			if err != nil && session == "" {
				unknown = append(unknown, fmt.Errorf("cannot tell whose session %s is: %w", d.Name(), err))
			}
			if err != nil || helperName(cwd) != id {
				continue
			}
			if cwd != dir && cwd != physical { // the name alone does not make it the helper's
				if session == "" {
					unknown = append(unknown, fmt.Errorf("session %s ran in %s, not in the helper's directory", d.Name(), cwd))
				}
				continue
			}
		}
		if held(p.Root, d.Name()) {
			return errors.New("the helper is still running")
		}
		removeUnused(p.Root, d.Name())
		if gone(p.Root, d.Name()) || session != "" && d.Name() != session {
			continue
		}
		err := withoutPrompt(ctx, p.CLI, p.Root, dir, func(client *acpexec.Client, created acp.NewSessionResponse) error {
			_, err := client.Prompt(ctx, acp.PromptRequest{SessionId: created.SessionId,
				Prompt: []acp.ContentBlock{acp.TextBlock("/session delete " + d.Name() + " --yes")}})
			return err
		})
		if err != nil {
			return err
		}
		if !gone(p.Root, d.Name()) {
			return errors.New("copilot kept the session")
		}
	}
	return errors.Join(unknown...) // one of these can be the helper's too
}

func gone(root, id string) bool {
	_, err := os.Lstat(sessionDir(root, id))
	return os.IsNotExist(err)
}
