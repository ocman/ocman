package kiro

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/ocruntime"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/platforms/provider"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
)

const (
	cliID   = "sess_f667b22e-011b-449d-b28e-496ff226b7f7" // started in the CLI
	newID   = "sess_24cddbeb-3f5e-4290-9c67-57750d52824f" // what session/new returns
	cloudID = "sess_a7e1b03f-7da5-4344-8b27-0b3ff1ae44b1"
)

func TestMain(m *testing.M) {
	restore := testutil.IsolateHost()
	code := m.Run()
	restore()
	os.Exit(code)
}

// fakeStore holds what the fake Kiro knows, as files that every one of its
// processes shares: <id>.turns has one prompt per line, and other files change
// its answers.
type fakeStore string

func (s fakeStore) path(name string) string { return filepath.Join(string(s), name) }
func (s fakeStore) has(name string) bool    { _, err := os.Stat(s.path(name)); return err == nil }
func (s fakeStore) read(name string) string {
	data, _ := os.ReadFile(s.path(name))
	return string(data)
}
func (s fakeStore) set(name, text string) {
	if err := os.WriteFile(s.path(name), []byte(text), 0o600); err != nil {
		panic(err)
	}
}
func (s fakeStore) add(name, line string) {
	f, err := os.OpenFile(s.path(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		panic(err)
	}
}
func (s fakeStore) lines(name string) []string {
	return strings.FieldsFunc(s.read(name), func(r rune) bool { return r == '\n' })
}

// TestKiroAgentProcess answers in the shapes recorded from Kiro CLI 3.14.0,
// including a signed-in turn with a shell command. The errors and the cloud
// session follow what Kiro reported signed out, or its documentation.
// It is a disposable stdio peer, never a real installed agent.
func TestKiroAgentProcess(t *testing.T) {
	if os.Getenv("OCMAN_KIRO_TEST_PROCESS") != "1" {
		return
	}
	store := fakeStore(os.Getenv("OCMAN_KIRO_TEST_STATE"))
	out := bufio.NewWriter(os.Stdout)
	raw := func(line string) { _, _ = out.WriteString(line + "\n"); _ = out.Flush() }
	var prompting json.RawMessage // the prompt that waits for a reply or a stop
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Result struct {
				Outcome struct {
					OptionID string `json:"optionId"`
				} `json:"outcome"`
			} `json:"result"`
			Params struct {
				SessionID  string                  `json:"sessionId"`
				Cwd        string                  `json:"cwd"`
				ConfigID   string                  `json:"configId"`
				Value      string                  `json:"value"`
				Prompt     []struct{ Text string } `json:"prompt"`
				McpServers json.RawMessage         `json:"mcpServers"`
			} `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &m) != nil {
			os.Exit(1)
		}
		id := m.Params.SessionID
		answer := func(to json.RawMessage, result string) {
			raw(`{"jsonrpc":"2.0","id":` + string(to) + `,"result":` + result + `}`)
		}
		reply := func(result string) { answer(m.ID, result) }
		fail := func(e string) { raw(`{"jsonrpc":"2.0","id":` + string(m.ID) + `,"error":` + e + `}`) }
		update := func(id, kind, body, message string, second int) {
			raw(fmt.Sprintf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%q,"update":{"sessionUpdate":%q,%s,"_meta":{"kiro":{"messageId":%q,"timestamp":"2026-12-31T10:00:%02d.000Z","replay":true}}}}}`,
				id, kind, body, message, second))
		}
		text := func(s string) string { return fmt.Sprintf(`"content":{"type":"text","text":%q}`, s) }
		entry := func(id, cwd, source string) string {
			return fmt.Sprintf(`{"sessionId":%q,"cwd":%q,"title":"Echo","updatedAt":"2026-12-31T10:01:%02dZ","_meta":{"kiro":{"agentMode":"vibe","source":%q,"executionTarget":{"kind":"local"},"status":"idle"}}}`,
				id, cwd, len(store.lines(id+".turns")), source)
		}
		switch m.Method {
		case "": // the answer to a permission request
			store.add("replies", m.Result.Outcome.OptionID)
			answer(prompting, `{"stopReason":"end_turn"}`)
		case "initialize":
			switch {
			case store.has("signed-out"):
				reply(`{"protocolVersion":1,"agentCapabilities":{"loadSession":false,"sessionCapabilities":{}},"authMethods":[{"id":"kiro-login","name":"Kiro Login"}]}`)
			case store.has("v2"):
				reply(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true},"authMethods":[]}`)
			default:
				reply(`{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"promptCapabilities":{"image":true},"mcpCapabilities":{"http":true,"sse":true},"sessionCapabilities":{"list":{},"close":{},"delete":{},"fork":{}}},"authMethods":[{"id":"aws-builder-id","name":"AWS Builder ID"}]}`)
			}
		case "session/list":
			if store.has("broken") {
				fail(`{"code":-32603,"message":"Internal error"}`)
				continue
			}
			var sessions []string
			for _, id := range []string{cliID, newID} {
				if store.has(id + ".cwd") {
					sessions = append(sessions, entry(id, store.read(id+".cwd"), "local"))
				}
			}
			if store.has("cloud") {
				sessions = append(sessions, entry(cloudID, "/work", "remote"))
			}
			reply(`{"sessions":[` + strings.Join(sessions, ",") + `]}`)
		case "session/new":
			store.set(newID+".cwd", m.Params.Cwd)
			store.add("servers", string(m.Params.McpServers))
			reply(`{"sessionId":"` + newID + `"}`)
		case "session/load":
			if !store.has(id + ".cwd") { // Kiro creates what it does not have
				store.set(id+".cwd", m.Params.Cwd)
				store.add("recreated", id)
			}
			for i, prompt := range store.lines(id + ".turns") {
				update(id, "user_message_chunk", text(prompt), fmt.Sprintf("p%d", i), 10*i)
				update(id, "agent_message_chunk", text("part one, "), fmt.Sprintf("a%d", i), 10*i+1)
				update(id, "agent_message_chunk", text("part two"), fmt.Sprintf("b%d", i), 10*i+2)
			}
			// Kiro reports state of its own around the reply.
			raw(`{"jsonrpc":"2.0","method":"_kiro/mcp/status","params":{"sessionId":"` + id + `","servers":[]}}`)
			raw(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + id + `","update":{"sessionUpdate":"session_info_update","_meta":{"kiro":{"kind":"context_usage","usagePercentage":0.9}}}}}`)
			reply(`{"_meta":{"id":"` + id + `"}}`)
		case "session/set_config_option":
			store.add("config", m.Params.ConfigID+"="+m.Params.Value)
			reply(`{"configOptions":[]}`)
		case "session/cancel":
			answer(prompting, `{"stopReason":"cancelled"}`)
		case "session/prompt":
			if store.has("held") {
				fail(`{"code":-32000,"message":"This session is loaded in another program, kiro (pid 7), which owns its execution.","data":{"errorType":"SessionHeldElsewhereError","retryErrorType":"CLIENT_ERROR"}}`)
				continue
			}
			prompt := m.Params.Prompt[0].Text
			store.add(id+".turns", prompt)
			prompting = m.ID
			switch prompt {
			case "wait":
				update(id, "agent_message_chunk", text("working"), "live", 1)
				continue
			case "ask":
				raw(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + id + `","update":{"sessionUpdate":"tool_call","toolCallId":"t1","title":"Create x","kind":"execute","status":"pending","rawInput":{"command":"touch x","description":"Create x","run_in_background":false},"_meta":{"kiro":{"toolOrigin":"default"}}}}}`)
				raw(`{"jsonrpc":"2.0","id":900,"method":"session/request_permission","params":{"sessionId":"` + id + `","toolCall":{"toolCallId":"t1","status":"pending","title":"touch x"},"options":[{"optionId":"accept","name":"Allow","kind":"allow_once"},{"optionId":"always-accept","name":"Always allow","kind":"allow_always"},{"optionId":"reject","name":"Deny","kind":"reject_once"},{"optionId":"always-reject","name":"Always deny","kind":"reject_always"}],"_meta":{"kiro":{"toolId":"run_command","command":"touch x","consent":{"capability":"shell","resource":"touch x","askType":"implicit"}}}}}`)
				continue
			}
			update(id, "agent_message_chunk", text("part one, "), "live-a", 1)
			update(id, "agent_message_chunk", text("part two"), "live-b", 2)
			reply(`{"stopReason":"end_turn"}`)
		case "session/close":
			reply(`{}`)
		default:
			if len(m.ID) != 0 {
				fail(`{"code":-32601,"message":"Method not found"}`)
			}
		}
	}
	os.Exit(0)
}

func newStore(t *testing.T) fakeStore {
	t.Helper()
	store := fakeStore(testutil.ShortTempDir(t, "krs-"))
	t.Setenv("OCMAN_KIRO_TEST_STATE", string(store))
	return store
}

func testConfig(t *testing.T) Config {
	t.Helper()
	dir := testutil.ShortTempDir(t, "kr-")
	storage, err := state.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storage.Close() })
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	return Config{Root: home, DataDir: dir, State: storage}
}

func fakeKiro(t *testing.T, cfg Config) *Platform {
	t.Helper()
	p, err := newPlatform(t.Context(), cfg, os.Args[0], acpexec.Options{
		Command: acpexec.Command{Executable: os.Args[0], Args: []string{"-test.run=TestKiroAgentProcess"}},
		Env:     append(os.Environ(), "OCMAN_KIRO_TEST_PROCESS=1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

// bindSession records newID as started by Ocman.
func bindSession(t *testing.T, p *Platform, binding string) {
	t.Helper()
	dir := filepath.Join(p.StateDir, fmt.Sprintf("managed-%x", sha256.Sum256([]byte(p.Root))))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, newID+".json"), []byte(binding), 0o600); err != nil {
		t.Fatal(err)
	}
}

// runningPlatform is a platform with its supervisor. Both start the fake
// through a kiro-cli script, which checks the arguments and the home.
func runningPlatform(t *testing.T) (*Platform, fakeStore) {
	t.Helper()
	store, bin, cfg := newStore(t), t.TempDir(), testConfig(t)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("KIRO_HOME", "/stale")
	testutil.WriteScript(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nexit 0\n")
	testutil.WriteScript(t, filepath.Join(bin, cliName), `#!/bin/sh
[ "$*" = --version ] && { echo 'kiro-cli 3.14.0'; exit 0; }
[ "$*" = 'acp --agent-engine=v3' ] && [ "$KIRO_HOME" = '`+cfg.Root+`' ] || exit 1
OCMAN_KIRO_TEST_PROCESS=1 exec '`+os.Args[0]+`' -test.run=TestKiroAgentProcess
`)
	p, err := NewManaged(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	p.Slot.Wait() // startup recovery ran before the supervisor was recorded

	socket := filepath.Join(testutil.ShortTempDir(t, "krk-"), "s")
	args := append([]string{"--socket", socket, "--spool", string(store), "--repo", cfg.DataDir}, providerCommand().Args(p.CLI, cfg.Root, p.StateDir)...)
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	done := make(chan error, 1)
	go func() { done <- providerCommand().Serve(ctx, args) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("supervisor: %v", err)
		}
	})
	eventually(t, "the supervisor", func() bool {
		a, err := provider.New(t.Context(), socket)
		if err == nil {
			a.Close()
		}
		return err == nil
	})
	identity := sha256.Sum256([]byte(p.Manager.Runtime.Identity()))
	if err := p.State.UpsertManagedProvider(t.Context(), ID, p.Root, state.ManagedInstance{
		RuntimeID: fmt.Sprintf("kiro-test-%x-run", identity[:3]), Endpoint: "unix://" + socket, Kind: ocruntime.KindProviderTmux,
	}); err != nil {
		t.Fatal(err)
	}
	return p, store
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}
