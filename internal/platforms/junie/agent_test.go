package junie

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
)

const managedID = "session-261231-123524-1itc"

func TestMain(m *testing.M) {
	restore := testutil.IsolateHost()
	modelWait, modelSettle = time.Second, 3*fakeModelDelay
	code := m.Run()
	restore()
	os.Exit(code)
}

// fakeAgent answers like Junie 26.12.2, with the shapes recorded from it. Like
// Junie, it keeps sessions and the registry of open ones in JUNIE_HOME.
type fakeAgent struct {
	home    string
	mu      sync.Mutex // guards out and offered
	out     *bufio.Writer
	offered string          // the model options published so far
	stop    chan struct{}   // ends the discovery of the open session
	pending json.RawMessage // the ID of a prompt that waits for an answer
	session string          // the session of that prompt
}

type fakeRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Result struct {
		Outcome struct {
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	} `json:"result"`
	Params struct {
		SessionID  string `json:"sessionId"`
		Cwd        string `json:"cwd"`
		ConfigID   string `json:"configId"`
		Value      string `json:"value"`
		McpServers []struct {
			Name string `json:"name"`
		} `json:"mcpServers"`
		Prompt []struct {
			Text string `json:"text"`
		} `json:"prompt"`
	} `json:"params"`
}

// TestJunieAgentProcess is a disposable stdio peer, never a real installed agent.
func TestJunieAgentProcess(t *testing.T) {
	if os.Getenv("OCMAN_JUNIE_TEST_PROCESS") != "1" {
		return
	}
	a := fakeAgent{home: os.Getenv("JUNIE_HOME"), out: bufio.NewWriter(os.Stdout)}
	for scanner := bufio.NewScanner(os.Stdin); scanner.Scan(); {
		var m fakeRequest
		if json.Unmarshal(scanner.Bytes(), &m) != nil {
			os.Exit(1)
		}
		a.serve(m)
	}
	os.Exit(0)
}

// raw sends one message, which must be a single line.
func (a *fakeAgent) raw(message string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, _ = a.out.WriteString(strings.ReplaceAll(message, "\n", "") + "\n")
	_ = a.out.Flush()
}

func (a *fakeAgent) reply(id json.RawMessage, result string) {
	a.raw(`{"jsonrpc":"2.0","id":` + string(id) + `,"result":` + result + `}`)
}
func (a *fakeAgent) fail(id json.RawMessage, code int, message string) {
	a.raw(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":%d,"message":%q}}`, id, code, message))
}
func (a *fakeAgent) update(session, u string) {
	a.raw(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + session + `","update":` + u + `}}`)
}
func (a *fakeAgent) say(session, id, text string) {
	a.update(session, fmt.Sprintf(`{"sessionUpdate":"agent_message_chunk","messageId":%q,"content":{"type":"text","text":%q}}`, id, text))
}

func (a *fakeAgent) path(parts ...string) string {
	return filepath.Join(append([]string{a.home}, parts...)...)
}
func (a *fakeAgent) is(name string) bool { _, err := os.Stat(a.path(name)); return err == nil }
func (a *fakeAgent) note(name, line string) {
	f, err := os.OpenFile(a.path(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		panic(err)
	}
}

func (a *fakeAgent) entry(session string) string {
	return a.path("processes", fmt.Sprintf("%d-%s-0f.json", os.Getpid(), session))
}

// open starts an empty session if id is unknown, as Junie does.
func (a *fakeAgent) open(id, cwd string) {
	for _, dir := range []string{a.path("sessions", id), a.path("processes")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			panic(err)
		}
	}
	entry := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"projectPath":%q,"startedAt":%d,"version":"4327.12"}`, os.Getpid(), id, cwd, time.Now().UnixMilli())
	if err := os.WriteFile(a.entry(id), []byte(entry), 0o600); err != nil {
		panic(err)
	}
	if err := os.WriteFile(a.path("sessions", id, "cwd"), []byte(cwd), 0o600); err != nil {
		panic(err)
	}
}

func fakeTurns(home, id string) []string {
	data, err := os.ReadFile(filepath.Join(home, "sessions", id, "turns"))
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

const (
	fakeModelDelay = 100 * time.Millisecond
	fakePro        = `{"value":"v1:6:custom:custom:pro","name":"Pro","description":"","_meta":{"jetbrains":{"air":{"version":1,"reasoningEfforts":{"values":["low","high"],"recommended":"high"}}}}}`
	fakeMini       = `{"value":"v1:6:custom:custom:team/mini","name":"Mini","description":""}`
)

// options lists the given models, or has no model option without any.
func (a *fakeAgent) options(models ...string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.offered = strings.Join(models, ",")
	options := `"configOptions":[{"type":"select","id":"mode","name":"Mode","currentValue":"default","options":[{"value":"default","name":"Default"}]}`
	if len(models) != 0 {
		options += `,{"type":"select","id":"model","name":"Model","category":"model","currentValue":"v1:6:custom:custom:pro","options":[{"group":"custom","name":"Custom","options":[` + a.offered + `]}]},
 {"type":"select","id":"effort","name":"Effort","currentValue":"high","options":[{"value":"low","name":"Low"},{"value":"high","name":"High"}]}`
	}
	return options + "]"
}

func (a *fakeAgent) offers(model string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return strings.Contains(a.offered, `"`+model)
}

// discover publishes the models in two steps after a session opened, as Junie
// does while it looks for the account's models and for local ones.
func (a *fakeAgent) discover(id string) {
	a.endDiscovery()
	if a.is("no-models") {
		return
	}
	stop := make(chan struct{})
	a.stop = stop
	go func() {
		for _, models := range [][]string{{fakePro}, {fakePro, fakeMini}} {
			select {
			case <-stop:
				return
			case <-time.After(fakeModelDelay):
			}
			a.update(id, `{"sessionUpdate":"config_option_update",`+a.options(models...)+`}`)
			if a.is("first-models-only") {
				// The client answers this only after it handled the update.
				a.raw(`{"jsonrpc":"2.0","id":901,"method":"session/request_permission","params":{"sessionId":"` + id + `","toolCall":{"toolCallId":"sync"},"options":[{"optionId":"deny","name":"No","kind":"reject_once"}]}}`)
				return
			}
		}
	}()
}

func (a *fakeAgent) endDiscovery() {
	if a.stop != nil {
		close(a.stop)
		a.stop = nil
	}
}

func (a *fakeAgent) serve(m fakeRequest) {
	id := m.Params.SessionID
	const turn = `{"sessionUpdate":"user_message_chunk","messageId":%q,"content":{"type":"text","text":%q}}`
	switch m.Method {
	case "initialize":
		a.note("args", strings.Join(os.Args[3:], " "))
		a.reply(m.ID, `{"protocolVersion":1,"agentInfo":{"name":"@jetbrains/junie","version":"26.12.2"},"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true},"sessionCapabilities":{"list":{},"resume":{},"delete":{},"close":{}}},"authMethods":[{"id":"jetbrains-account","name":"JetBrains Account"}]}`)
	case "session/list":
		a.note("lists", "")
		dirs, _ := os.ReadDir(a.path("sessions"))
		sessions := []string{}
		for _, dir := range dirs {
			turns := fakeTurns(a.home, dir.Name())
			cwd, _ := os.ReadFile(a.path("sessions", dir.Name(), "cwd"))
			if len(turns) != 0 { // Junie lists no session before its first prompt
				sessions = append(sessions, fmt.Sprintf(`{"sessionId":%q,"cwd":%q,"title":"Started in the CLI","updatedAt":"2026-12-31T11:35:%02dZ"}`, dir.Name(), cwd, len(turns)))
			}
		}
		a.reply(m.ID, `{"sessions":[`+strings.Join(sessions, ",")+`]}`)
	case "session/new":
		if a.is("signed-out") {
			a.fail(m.ID, -32000, "Authentication is required before this operation can be performed.")
			return
		}
		id = managedID
		if filepath.Base(m.Params.Cwd) == "models" {
			id = "session-261231-130000-list"
		}
		a.open(id, m.Params.Cwd)
		a.note("created", id)
		a.reply(m.ID, `{`+a.options()+`,"sessionId":"`+id+`"}`)
		a.discover(id)
	case "session/load":
		a.open(id, m.Params.Cwd)
		for _, server := range m.Params.McpServers {
			a.note("servers", server.Name)
		}
		a.note("loads", id)
		for i, text := range fakeTurns(a.home, id) {
			a.update(id, fmt.Sprintf(turn, fmt.Sprintf("prompt-261231-1235%02d-x%d", i, i), text))
			a.say(id, fmt.Sprintf("answer-%d", i), "done")
		}
		a.reply(m.ID, `{`+a.options()+`}`)
		a.discover(id)
		a.update(id, `{"sessionUpdate":"available_commands_update","availableCommands":[]}`)
		if a.is("failed") {
			a.say(id, "error", "The last prompt failed")
		}
	case "session/set_config_option":
		if m.Params.ConfigID == "model" && !a.offers(m.Params.Value) {
			a.fail(m.ID, -32602, "Unsupported or unavailable Junie model config value")
			return
		}
		a.note("config", m.Params.ConfigID+"="+m.Params.Value)
		a.reply(m.ID, `{"configOptions":[]}`)
	case "session/prompt":
		a.prompt(m)
	case "session/cancel":
		a.say(a.session, "interrupted", "Task was interrupted")
		a.reply(a.pending, `{"stopReason":"cancelled"}`)
	case "session/close":
		a.endDiscovery()
		_ = os.Remove(a.entry(id))
		a.reply(m.ID, `{}`)
	case "session/delete":
		a.endDiscovery()
		_ = os.Remove(a.entry(id))
		_ = os.RemoveAll(a.path("sessions", id))
		a.reply(m.ID, `{}`)
	case "": // the answer to a permission request
		if string(m.ID) == "901" {
			a.note("received", "")
			return
		}
		a.say(a.session, "answered", m.Result.Outcome.OptionID)
		a.reply(a.pending, `{"stopReason":"end_turn"}`)
	default:
		a.fail(m.ID, -32601, "Method not supported")
	}
}

func (a *fakeAgent) prompt(m fakeRequest) {
	id, text := m.Params.SessionID, m.Params.Prompt[0].Text
	if !a.offers("") {
		a.fail(m.ID, -32002, "No models are currently available for submission")
		return
	}
	a.pending, a.session = m.ID, id
	if text == "fail" { // answered as cancelled, and the reason is not stored
		a.note("failed", "")
		addTurn(a.home, id, text)
		a.say(id, "error", "The API key was rejected.\nCheck your account.")
		a.reply(m.ID, `{"stopReason":"cancelled"}`)
		return
	}
	addTurn(a.home, id, text)
	switch text {
	case "wait":
		a.say(id, "working", "Working")
	case "touch":
		a.update(id, `{"sessionUpdate":"tool_call","toolCallId":"c1","title":"touch x","kind":"execute","status":"pending"}`)
		a.raw(`{"jsonrpc":"2.0","id":900,"method":"session/request_permission","params":{"sessionId":"` + id + `","toolCall":{"toolCallId":"c1","title":"touch x"},"options":[{"optionId":"allow","name":"Yes","kind":"allow_once"},{"optionId":"deny","name":"No","kind":"reject_once"}]}}`)
	default:
		a.say(id, "answer", "done")
		a.reply(m.ID, `{"stopReason":"end_turn"}`)
	}
}

// addTurn stores a turn of a session in the fake's home.
func addTurn(home, id, prompt string) {
	dir := filepath.Join(home, "sessions", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		panic(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "turns"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if _, err := f.WriteString(prompt + "\n"); err != nil {
		panic(err)
	}
}

// addSession stores a session with one turn, as the CLI would.
func addSession(t *testing.T, home, id, cwd string) {
	t.Helper()
	addTurn(home, id, "one")
	if err := os.WriteFile(filepath.Join(home, "sessions", id, "cwd"), []byte(cwd), 0o600); err != nil {
		t.Fatal(err)
	}
}

// holdSession records that a live process other than Ocman's has a session open.
func holdSession(t *testing.T, home, id string, pid int, startedAt time.Time) (path string) {
	t.Helper()
	dir := filepath.Join(home, "processes")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, fmt.Sprintf("%d-%s-cli.json", pid, id))
	entry := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"projectPath":"/work","startedAt":%d,"version":"4327.12"}`, pid, id, startedAt.UnixMilli())
	if err := os.WriteFile(path, []byte(entry), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func lines(t *testing.T, home, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func testConfig(t *testing.T) Config {
	t.Helper()
	dir := testutil.ShortTempDir(t, "jn-")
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

// fakeCLI is an installed junie that runs the fake agent.
func fakeCLI(t *testing.T) string {
	t.Helper()
	cli := filepath.Join(t.TempDir(), "junie")
	testutil.WriteScript(t, cli, `#!/bin/sh
[ "$JUNIE_HOME" = /stale ] && exit 1 # Junie opens its home for every command
[ "$*" = --version ] && { echo 'Junie version: 26.12.2 (4327.12)'; exit 0; }
OCMAN_JUNIE_TEST_PROCESS=1 exec '`+os.Args[0]+`' -test.run=TestJunieAgentProcess -- "$@"
`)
	return cli
}

func fakeJunie(t *testing.T, cfg Config) *Platform {
	t.Helper()
	p, err := newPlatform(t.Context(), cfg, fakeCLI(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func send(t *testing.T, p *Platform, text string) error {
	t.Helper()
	return p.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: managedID, Message: text})
}
