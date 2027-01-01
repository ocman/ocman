package copilot

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/testutil"
)

// TestCopilotHelperProcess is a fake copilot that answers one prompt, with the
// output, files and signals of Copilot 1.0.129.
func TestCopilotHelperProcess(t *testing.T) {
	if os.Getenv("OCMAN_COPILOT_TEST_PROCESS") != "helper" {
		return
	}
	args := os.Args[slices.Index(os.Args, "--")+1:]
	home := os.Getenv("COPILOT_HOME")
	prompt, _ := io.ReadAll(os.Stdin)
	cwd, _ := os.Getwd()
	hooks, _ := os.ReadFile(".github/copilot/settings.json")
	appendTo(filepath.Join(home, "helper-args"), strings.Join(args, " "))
	appendTo(filepath.Join(home, "helper-hooks"), string(hooks))
	line, _ := json.Marshal(string(prompt))
	appendTo(filepath.Join(home, "helper-prompts"), string(line))
	scenario, _ := os.ReadFile(filepath.Join(home, "helper-scenario"))

	id := uuid.NewString()
	dir := sessionDir(home, id)
	_ = os.MkdirAll(dir, 0o700)
	hold(dir)
	_ = os.WriteFile(filepath.Join(dir, workspaceFile), fmt.Appendf(nil, "id: %s\ncwd: %s\nname: %s\n", id, cwd, line), 0o600)
	emit := func(kind string, data any) {
		e := event(kind, uuid.NewString(), time.Now(), data)
		appendTo(filepath.Join(dir, eventsFile), e)
		fmt.Println(e)
	}
	version, code := "1.0.129", 0
	if string(scenario) == string(platformtest.HelperUnenforced) {
		version = "1.0.114"
	}
	emit("session.start", map[string]string{"sessionId": id, "copilotVersion": version})
	emit("user.message", map[string]string{"content": string(prompt)})
	usage := `{"modelMetrics":{"gpt-5.6":{"usage":{"inputTokens":1000,"outputTokens":20,"cacheReadTokens":400,"cacheWriteTokens":3}}}}`
	switch platformtest.HelperScenario(scenario) {
	case platformtest.HelperHangs:
		time.Sleep(time.Minute)
	case platformtest.HelperFails:
		emit("session.error", map[string]string{"errorType": "quota", "message": platformtest.HelperFailure})
		code = 1
	case platformtest.HelperUsesTool:
		_ = os.WriteFile("usage.json", []byte(usage), 0o600)
		emit("tool.execution_start", map[string]string{"toolName": "bash"})
		time.Sleep(time.Minute)
	case "silent":
		os.Exit(0)
	case "broken":
		fmt.Println("not JSON")
	case "crash":
		os.Exit(3)
	default:
		emit("assistant.message", map[string]any{"content": platformtest.HelperAnswer, "toolRequests": []any{}})
	}
	_ = os.WriteFile("usage.json", []byte(usage), 0o600)
	fmt.Printf(`{"type":"result","exitCode":%d}`+"\n", code)
	os.Exit(code)
}

// helperPlatform is a platform next to a session the user started in the CLI.
func helperPlatform(t *testing.T, scenario platformtest.HelperScenario) *Platform {
	t.Helper()
	fakePath(t)
	cfg := testConfig(t)
	writeSession(t, cfg.Root, cliID, "cwd: /work\nname: Started in the CLI\n", cliTurn("one", 1)...)
	if err := os.WriteFile(filepath.Join(cfg.Root, "helper-scenario"), []byte(scenario), 0o600); err != nil {
		t.Fatal(err)
	}
	return newTestPlatform(t, cfg)
}

func helperSessions(p *Platform) (ids []string) {
	dirs, _ := os.ReadDir(sessionsDir(p.Root))
	for _, d := range dirs {
		if d.Name() != cliID {
			ids = append(ids, d.Name())
		}
	}
	return ids
}

func helperRequest() platforms.ToolFreeHelperRequest {
	return platforms.ToolFreeHelperRequest{ID: platforms.NewHelperID(), System: "Answer the side question.", Prompt: "What is @this?", Model: "copilot/gpt-5.6#high"}
}

func TestToolFreeHelperConformance(t *testing.T) {
	platformtest.ToolFreeHelperConformance(t, func(t *testing.T, scenario platformtest.HelperScenario) platformtest.HelperHarness {
		p := helperPlatform(t, scenario)
		return platformtest.HelperHarness{
			Helper: p, Directory: t.TempDir(), Model: "copilot/gpt-5.6", Control: "Started in the CLI",
			Prompts: func() (out []string) {
				data, _ := os.ReadFile(filepath.Join(p.Root, "helper-prompts"))
				for line := range strings.Lines(string(data)) {
					var prompt string
					if err := json.Unmarshal([]byte(line), &prompt); err != nil {
						t.Error(err)
					}
					out = append(out, prompt)
				}
				return out
			},
			Alive: func() []string {
				dirs, _ := filepath.Glob(filepath.Join(p.StateDir, "helpers", "*"))
				return append(dirs, helperSessions(p)...)
			},
			Running: func() (out []string) {
				for _, id := range helperSessions(p) {
					if helper, _ := isHelper(t.Context(), p.Root, id); helper && held(p.Root, id) {
						if _, err := os.Stat(filepath.Join(p.Root, "helper-prompts")); err == nil {
							out = append(out, id)
						}
					}
				}
				return out
			},
			Observed: func() string {
				entries, err := p.HistoryInventory(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				seen := []any{entries}
				for _, id := range append(helperSessions(p), cliID) {
					snapshot, err := p.HistorySnapshot(t.Context(), id)
					if err != nil && !errors.Is(err, platforms.ErrNotFound) {
						t.Fatal(err)
					}
					seen = append(seen, snapshot)
				}
				data, err := json.Marshal(seen)
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			},
		}
	})
}

func TestAHelperRunsWithoutToolsOrHooks(t *testing.T) {
	p := helperPlatform(t, platformtest.HelperAnswers)
	result, err := p.RunToolFreeHelper(t.Context(), helperRequest())
	if err != nil {
		t.Fatal(err)
	}
	want := platforms.HelperUsage{Provider: "copilot", Model: "gpt-5.6", TokensInput: 600, TokensOutput: 20, TokensCacheRead: 400, TokensCacheWrite: 3}
	if len(result.Usage) != 1 || result.Usage[0] != want {
		t.Errorf("usage = %+v", result.Usage)
	}
	for file, want := range map[string]string{
		"helper-args":    strings.Join(helperArgs, " ") + " --model gpt-5.6 --reasoning-effort high\n",
		"helper-hooks":   `{"disableAllHooks":true}` + "\n",
		"helper-prompts": `"Answer the side question.\n\nWhat is @` + "\u200b" + `this?"` + "\n",
	} {
		if got, err := os.ReadFile(filepath.Join(p.Root, file)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v", file, got, err)
		}
	}
	if !slices.Contains(helperArgs, "--available-tools=") {
		t.Error("the helper has tools")
	}
}

func TestAHelperThatBreaksHasNoAnswer(t *testing.T) {
	for scenario, want := range map[platformtest.HelperScenario]string{"silent": "without an answer", "broken": "unreadable", "crash": "exit status 3"} {
		p := helperPlatform(t, scenario)
		result, err := p.RunToolFreeHelper(t.Context(), helperRequest())
		if err == nil || !strings.Contains(err.Error(), want) || result == nil || result.Text != "" {
			t.Errorf("%s = %+v, %v", scenario, result, err)
		}
		if left := helperSessions(p); len(left) != 0 {
			t.Errorf("%s left %v", scenario, left)
		}
	}
}

// An older Copilot ignores the empty list and offers every tool.
func TestAHelperNeedsACopilotThatCanRemoveEveryTool(t *testing.T) {
	p := helperPlatform(t, platformtest.HelperAnswers)
	for body, unsupported := range map[string]bool{"echo 1.0.114": true, "echo unknown": false, "exit 1": false} {
		testutil.WriteScript(t, p.CLI, "#!/bin/sh\n"+body+"\n")
		if _, err := p.RunToolFreeHelper(t.Context(), helperRequest()); err == nil || errors.Is(err, platforms.ErrUnsupported) != unsupported {
			t.Errorf("%s = %v", body, err)
		}
	}
	if _, err := os.Stat(filepath.Join(p.StateDir, "helpers")); !os.IsNotExist(err) {
		t.Errorf("a refused helper left files: %v", err)
	}
}

// An Ocman that crashed leaves the process running, with the conversation in it.
func TestAHelperThatOutlivedOcmanIsStopped(t *testing.T) {
	p := helperPlatform(t, platformtest.HelperHangs)
	id := platforms.NewHelperID()
	dir := p.helperDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(p.CLI, helperArgs...)
	cmd.Dir, cmd.Env, cmd.SysProcAttr = dir, childEnv(p.Root), &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = cmd.Wait() }()
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); <-done })
	eventually(t, "the helper", func() bool {
		ids := helperSessions(p)
		return len(ids) == 1 && held(p.Root, ids[0])
	})
	// Another process has the recorded ID by now.
	started, err := startTime(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	stale, _ := json.Marshal(helperProcess{PID: cmd.Process.Pid, Started: started - time.Minute.Milliseconds()})
	if err := os.WriteFile(filepath.Join(dir, helperProcessFile), stale, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.CleanToolFreeHelper(t.Context(), id); !errors.Is(err, platforms.ErrHelperNotCleaned) {
		t.Fatalf("an unknown process = %v", err)
	}
	if err := recordHelper(dir, cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if err := p.CleanToolFreeHelper(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if left := helperSessions(p); len(left) != 0 {
		t.Fatalf("sessions left: %v", left)
	}
}

func TestAnUnrecordedHelperIsStopped(t *testing.T) {
	p := helperPlatform(t, platformtest.HelperAnswers)
	testutil.WriteScript(t, p.CLI, `#!/bin/sh
[ "$*" = --version ] && { echo 'GitHub Copilot CLI 1.0.129.'; exit 0; }
echo starting
: > started
exec sleep 60
`)
	previous, broken := recordHelper, errors.New("disk full")
	t.Cleanup(func() { recordHelper = previous })
	recordHelper = func(dir string, _ int) error {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
				return broken
			}
		}
		return errors.New("no early output")
	}
	done := make(chan error, 1)
	go func() {
		_, err := p.RunToolFreeHelper(t.Context(), helperRequest())
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, broken) {
			t.Fatalf("run = %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the run waits for output that nothing reads")
	}
}

func TestAHelpersSessionIsInNoInventory(t *testing.T) {
	p, ctx := helperPlatform(t, platformtest.HelperAnswers), t.Context()
	session, recorded, dir := uuid.NewString(), uuid.NewString(), p.helperDir(platforms.NewHelperID())
	writeSession(t, p.Root, session, "cwd: "+dir+"\nname: private question\n", cliTurn("quoted", 1)...)
	defer hold(sessionDir(p.Root, session))()
	// Only the record of this one tells where it ran.
	writeSession(t, p.Root, recorded, "", append(cliTurn("quoted", 1),
		event("session.start", "s", time.Unix(1, 0), map[string]any{"context": map[string]string{"cwd": dir}}))...)
	if rows, err := p.WorktreeRuntimeSessions(ctx); err != nil || len(rows) != 1 || rows[0].ID != cliID {
		t.Fatalf("inventory = %+v, %v", rows, err)
	}
	if entries, err := p.HistoryInventory(ctx); err != nil || len(entries) != 1 || entries[0].ID != cliID {
		t.Fatalf("history = %+v, %v", entries, err)
	}
	for _, id := range []string{session, recorded} {
		if row, err := p.SessionIdentityMetadata(ctx, id); !errors.Is(err, platforms.ErrNotFound) {
			t.Errorf("metadata = %+v, %v", row, err)
		}
		if got, err := p.HistorySnapshot(ctx, id); !errors.Is(err, platforms.ErrNotFound) {
			t.Errorf("snapshot = %+v, %v", got, err)
		}
	}
}

func TestARunNotesItsSessionForTheCleanup(t *testing.T) {
	p, req := helperPlatform(t, platformtest.HelperAnswers), helperRequest()
	appendTo(filepath.Join(p.Root, "keep"), "") // so the cleanup fails and leaves the note
	if _, err := p.RunToolFreeHelper(t.Context(), req); !errors.Is(err, platforms.ErrHelperNotCleaned) {
		t.Fatalf("run = %v", err)
	}
	ids := helperSessions(p)
	if note, err := os.ReadFile(filepath.Join(p.helperDir(req.ID), helperSessionFile)); err != nil || len(ids) != 1 || string(note) != ids[0] {
		t.Fatalf("noted %q, %v; sessions %q", note, err, ids)
	}
}

func TestAHelpersSessionIsFoundWithoutItsWorkspaceFile(t *testing.T) {
	for name, tc := range map[string]struct {
		named, recorded, kept bool
	}{
		"the run named it":      {named: true},
		"its record has the ID": {recorded: true},
		"nothing tells":         {kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			p, id, session := helperPlatform(t, platformtest.HelperAnswers), platforms.NewHelperID(), uuid.NewString()
			dir := p.helperDir(id)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			events := cliTurn("quoted", 1)
			if tc.recorded {
				events = append(events, event("session.start", "s", time.Unix(1, 0), map[string]any{"context": map[string]string{"cwd": dir}}))
			}
			writeSession(t, p.Root, session, "{", events...)
			if tc.named {
				if err := os.WriteFile(filepath.Join(dir, helperSessionFile), []byte(session), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := p.CleanToolFreeHelper(t.Context(), id)
			if errors.Is(err, platforms.ErrHelperNotCleaned) != tc.kept || (err != nil) != tc.kept || gone(p.Root, session) == tc.kept || gone(p.Root, cliID) {
				t.Fatalf("clean = %v; session gone = %v", err, gone(p.Root, session))
			}
			if _, err := os.Stat(dir); os.IsNotExist(err) == tc.kept {
				t.Fatalf("the helper's directory: %v", err)
			}
		})
	}
}

// Nothing noted which session the helper had, and an earlier one is unreadable.
func TestAnUnreadableSessionDoesNotKeepAHelpersSession(t *testing.T) {
	p, id := helperPlatform(t, platformtest.HelperAnswers), platforms.NewHelperID()
	unreadable, session := "00000000-0000-4000-8000-000000000000", "ffffffff-ffff-4fff-8fff-ffffffffffff"
	if err := os.MkdirAll(p.helperDir(id), 0o700); err != nil {
		t.Fatal(err)
	}
	writeSession(t, p.Root, unreadable, "{", cliTurn("other", 1)...)
	writeSession(t, p.Root, session, "cwd: "+p.helperDir(id)+"\n", cliTurn("quoted", 1)...)
	err := p.CleanToolFreeHelper(t.Context(), id)
	if !errors.Is(err, platforms.ErrHelperNotCleaned) || !strings.Contains(err.Error(), unreadable) {
		t.Fatalf("clean = %v; the unreadable session can be the helper's too", err)
	}
	if !gone(p.Root, session) || gone(p.Root, unreadable) || gone(p.Root, cliID) {
		t.Fatalf("the helper's session gone = %v", gone(p.Root, session))
	}
	if err := os.WriteFile(filepath.Join(sessionDir(p.Root, unreadable), workspaceFile), []byte("cwd: /work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.CleanToolFreeHelper(t.Context(), id); err != nil || gone(p.Root, unreadable) {
		t.Fatalf("clean once it is readable = %v", err)
	}
}

// A conversation in a directory that only has the helper's name is not its own.
func TestTheNameOfAHelperDoesNotMakeASessionItsOwn(t *testing.T) {
	for _, noted := range []bool{true, false} {
		t.Run(fmt.Sprintf("noted %v", noted), func(t *testing.T) {
			p, id := helperPlatform(t, platformtest.HelperAnswers), platforms.NewHelperID()
			session, same, unused, other := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
			dir := p.helperDir(id)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			writeSession(t, p.Root, session, "cwd: "+dir+"\n", cliTurn("quoted", 1)...)
			writeSession(t, p.Root, unused, "cwd: "+dir+"\n")
			writeSession(t, p.Root, other, "cwd: /elsewhere/"+id+"\n", cliTurn("mine", 1)...)
			if noted {
				writeSession(t, p.Root, same, "cwd: "+dir+"\n", cliTurn("not the noted one", 1)...)
				if err := os.WriteFile(filepath.Join(dir, helperSessionFile), []byte(session), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// Without a note the other one could still be the helper's, so the retry stays.
			if err := p.CleanToolFreeHelper(t.Context(), id); (err == nil) != noted {
				t.Fatalf("clean = %v", err)
			}
			if !gone(p.Root, session) || !gone(p.Root, unused) || gone(p.Root, other) || gone(p.Root, same) == noted {
				t.Fatalf("sessions left: %v", helperSessions(p))
			}
		})
	}
}

func TestOnlyAHelpersOwnSessionIsDeleted(t *testing.T) {
	p := helperPlatform(t, platformtest.HelperAnswers)
	for _, id := range []string{"", cliID, "helper_../x"} {
		if err := p.CleanToolFreeHelper(t.Context(), id); err == nil {
			t.Errorf("%q was accepted", id)
		}
		if _, err := p.RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{ID: id}); err == nil {
			t.Errorf("%q ran", id)
		}
	}
	// What an Ocman that crashed left behind, next to another running helper.
	id, other, session, otherSession := platforms.NewHelperID(), platforms.NewHelperID(), uuid.NewString(), uuid.NewString()
	for helper, native := range map[string]string{id: session, other: otherSession} {
		if err := os.MkdirAll(p.helperDir(helper), 0o700); err != nil {
			t.Fatal(err)
		}
		writeSession(t, p.Root, native, "cwd: "+p.helperDir(helper)+"\n", cliTurn("quoted", 1)...)
	}
	release := hold(sessionDir(p.Root, session))
	if err := p.CleanToolFreeHelper(t.Context(), id); !errors.Is(err, platforms.ErrHelperNotCleaned) || gone(p.Root, session) {
		t.Fatalf("a running helper = %v", err)
	}
	release()
	if err := os.WriteFile(filepath.Join(p.Root, "keep"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.CleanToolFreeHelper(t.Context(), id); !errors.Is(err, platforms.ErrHelperNotCleaned) {
		t.Fatalf("a session Copilot kept = %v", err)
	}
	if err := os.Remove(filepath.Join(p.Root, "keep")); err != nil {
		t.Fatal(err)
	}
	if err := p.CleanToolFreeHelper(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if !gone(p.Root, session) || gone(p.Root, otherSession) || gone(p.Root, cliID) || len(helperSessions(p)) != 1 {
		t.Fatalf("sessions left: %v", helperSessions(p))
	}
	if _, err := os.Stat(p.helperDir(id)); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
