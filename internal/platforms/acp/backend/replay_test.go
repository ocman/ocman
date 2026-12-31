package acpbackend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/mcpauth"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/providerprotocol"
)

const replayPath = "/sessions/" + fakeID

func replaySession(t *testing.T) (*backend, Options, *session) {
	t.Helper()
	opts := replayOptions(t)
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	var created platforms.CreateSessionResponse
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, &created)
	return b, opts, b.get(created.ID)
}

func sendReplay(t *testing.T, b *backend, body string, status db.SessionStatus) {
	t.Helper()
	call(t, b, http.MethodPost, replayPath+"/send", body, 204, nil)
	waitStatus(t, b, status)
}

// storedReplay is what ingestion makes of the agent's stored conversation.
func storedReplay(t *testing.T, opts Options) *db.HistorySnapshot {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(opts.Dir, "stored.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	conv := acpexec.NewReplayConverter(fakeID, 1)
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		n := acp.SessionNotification{Meta: acp.Meta{"agentTimestampMs": json.RawMessage(fmt.Sprint(1000 + i))}}
		if err := json.Unmarshal([]byte(line), &n.Update); err != nil {
			t.Fatal(err)
		}
		conv.SetOrigin(replayOrigin(n))
		conv.Apply(n.Update)
	}
	snapshot := &db.HistorySnapshot{}
	snapshot.Messages, snapshot.Parts, _, _ = conv.Build()
	return snapshot
}

func storedPartIDs(snapshot *db.HistorySnapshot) []string {
	var ids []string
	for _, p := range snapshot.Parts {
		ids = append(ids, p.ID)
	}
	return ids
}

// shownParts applies the snapshot's events and returns its parts in order.
func shownParts(t *testing.T, b *backend) (ids []string, byID map[string]map[string]any) {
	t.Helper()
	events, err := b.snapshot(t.Context(), fakeID)
	if err != nil {
		t.Fatal(err)
	}
	byID = map[string]map[string]any{}
	for _, ev := range events {
		var props struct{ Part map[string]any }
		if ev.Type == "message.part.updated" && json.Unmarshal(ev.Properties, &props) == nil {
			id := props.Part["id"].(string)
			ids, byID[id] = append(ids, id), props.Part
		}
	}
	return ids, byID
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func locked(opts Options) bool {
	_, err := os.Stat(filepath.Join(opts.Dir, "lock"))
	return err == nil
}

func confirmReplay(t *testing.T, b *backend, snapshot *db.HistorySnapshot) {
	t.Helper()
	body, err := json.Marshal(HistoryConfirmation(snapshot))
	if err != nil {
		t.Fatal(err)
	}
	call(t, b, http.MethodPost, replayPath+"/history-confirmed", string(body), 204, nil)
}

func TestReplayTurnsUseStoredIDsAndReleaseTheSession(t *testing.T) {
	b, opts, s := replaySession(t)
	child := s.client
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	if locked(opts) {
		t.Fatal("the session is still open after its turn")
	}
	stored := storedReplay(t, opts)
	if ids, _ := shownParts(t, b); !slices.Equal(ids, storedPartIDs(stored)) || len(ids) != 3 {
		t.Fatalf("shown %q, stored %q", ids, storedPartIDs(stored))
	}
	// Unconfirmed content blocks acknowledgment, confirmed content does not.
	var snapshot providerprotocol.Snapshot
	call(t, b, http.MethodGet, replayPath+"/snapshot", "", 200, &snapshot)
	ack := fmt.Sprintf(`{"sequence":%d}`, snapshot.Cursor)
	call(t, b, http.MethodPost, replayPath+"/ack", ack, 409, nil)
	confirmReplay(t, b, stored)
	if !b.canAck(s) {
		t.Fatal("a confirmed turn is still retained")
	}
	call(t, b, http.MethodPost, replayPath+"/ack", ack, 204, nil)

	sendReplay(t, b, `{"Message":"tools"}`, db.StatusDone)
	stored = storedReplay(t, opts)
	want := storedPartIDs(stored)[3:]
	ids, parts := shownParts(t, b)
	if !slices.Equal(ids, want) || ids[0] != fakeID+":acp:2:text" || ids[3] != fakeID+":acp:3:tool:"+replayTool {
		t.Fatalf("shown %q, stored %q", ids, want)
	}
	if state := parts[ids[3]]["state"].(map[string]any); state["status"] != "completed" || state["output"] != "hi\n" {
		t.Fatalf("tool = %v", parts[ids[3]])
	}
	if s.client != child {
		t.Fatal("the agent process was not kept for the next turn")
	}
	if last := b.lifecycle(s).LatestMessageID; last != fakeID+":acp:3" {
		t.Fatalf("latest message = %q", last)
	}
}

func TestReplayStreamsPartsInOrderUnderStoredIDs(t *testing.T) {
	b, opts, _ := replaySession(t)
	if err := os.WriteFile(filepath.Join(opts.Dir, "wait"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"tools"}`, 204, nil)
	id := fakeID + ":acp:1:"
	want := []string{fakeID + ":acp:0:text", id + "reasoning", id + "text", id + "tool:" + replayTool, id + "reasoning:1", id + "text:1"}
	eventually(t, "the live parts", func() bool { ids, _ := shownParts(t, b); return slices.Equal(ids, want) })
	_, parts := shownParts(t, b)
	if parts[want[2]]["text"] != "first second" || parts[want[4]]["text"] != " Done." || parts[want[3]]["tool"] != "bash" {
		t.Fatalf("parts = %v", parts)
	}
	call(t, b, http.MethodPost, replayPath+"/abort", `{}`, 204, nil)
	waitStatus(t, b, db.StatusInterrupted)
	if ids := storedPartIDs(storedReplay(t, opts)); !slices.Equal(ids, want) {
		t.Fatalf("stored %q, streamed %q", ids, want)
	}
}

func TestReplayRefusesSessionOpenElsewhere(t *testing.T) {
	b, opts, s := replaySession(t)
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	child, lock := s.client, filepath.Join(opts.Dir, "lock")
	if err := os.WriteFile(lock, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	var failure struct{ Error, Message string }
	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"again"}`, 409, &failure)
	if !strings.Contains(failure.Error+failure.Message, "open in another Replayer program") {
		t.Fatalf("failure = %+v", failure)
	}
	if b.sup.Active(fakeID) || b.lifecycle(s).Status != db.StatusDone {
		t.Fatal("a refused send started a turn")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	sendReplay(t, b, `{"Message":"again"}`, db.StatusDone)
	if s.client != child {
		t.Fatal("the refusal ended the agent process")
	}
}

func TestReplayAbortAndRejectedPermissionInterrupt(t *testing.T) {
	b, opts, s := replaySession(t)
	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"abort"}`, 204, nil)
	waitChunks(t, b)
	call(t, b, http.MethodPost, replayPath+"/abort", `{}`, 204, nil)
	waitStatus(t, b, db.StatusInterrupted)

	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"permission"}`, 204, nil)
	id := waitPrompt(t, b, false)["id"].(string)
	call(t, b, http.MethodPost, "/permissions/"+id+"/reply", `{"Reply":"reject"}`, 204, nil)
	waitStatus(t, b, db.StatusInterrupted)
	if locked(opts) {
		t.Fatal("an interrupted turn kept the session open")
	}
	if ids, _ := shownParts(t, b); !slices.Equal(ids, storedPartIDs(storedReplay(t, opts))) {
		t.Fatalf("shown %q", ids)
	}
	confirmReplay(t, b, storedReplay(t, opts))
	if !b.canAck(s) {
		t.Fatal("confirmed interrupted turns are still retained")
	}
}

// A request describes a change to the call the agent already reported, so it can
// leave out the command.
func TestReplayPermissionUsesTheReportedToolCall(t *testing.T) {
	b, _, _ := replaySession(t)
	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"permission for a known call"}`, 204, nil)
	asked := waitPrompt(t, b, false)
	metadata, _ := asked["metadata"].(map[string]any)
	if patterns := asked.StringsField("patterns"); asked["permission"] != "bash" || !slices.Equal(patterns, []string{"cp a b"}) || metadata["command"] != "cp a b" {
		t.Fatalf("asked %+v", asked)
	}
	call(t, b, http.MethodPost, "/permissions/"+asked["id"].(string)+"/reply", `{"Reply":"reject"}`, 204, nil)
	waitStatus(t, b, db.StatusInterrupted)
}

func TestReplayKeepsStreamedAnswerWhenItCannotBeReadBack(t *testing.T) {
	for name, prompt := range map[string]string{"load fails": "hello", "agent exits": "crash"} {
		t.Run(name, func(t *testing.T) {
			b, opts, s := replaySession(t)
			fails := filepath.Join(opts.Dir, "load-fails")
			if err := os.WriteFile(fails, nil, 0600); err != nil {
				t.Fatal(err)
			}
			want := db.StatusDone
			if prompt == "crash" {
				want = db.StatusError
			}
			sendReplay(t, b, `{"Message":"`+prompt+`"}`, want)
			ids, _ := shownParts(t, b)
			if stored := storedPartIDs(storedReplay(t, opts)); prompt == "hello" && !slices.Equal(ids, stored) {
				t.Fatalf("shown %q, stored %q", ids, stored)
			}
			if len(ids) == 0 || b.canAck(s) {
				t.Fatalf("lost the streamed answer: %q", ids)
			}
			if prompt == "hello" {
				if locked(opts) {
					t.Fatal("a failed read left the session open")
				}
				call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"again"}`, 422, nil)
				if err := os.Remove(fails); err != nil {
					t.Fatal(err)
				}
				sendReplay(t, b, `{"Message":"again"}`, db.StatusDone)
			}
			// Nobody confirmed them, so they are let go in the end.
			expireRetained(b)
			b.sweepRetained(t.Context())
			if !b.canAck(s) {
				t.Fatal("expired turns are still retained")
			}
		})
	}
}

func TestReplayRetractsWhatTheAgentDidNotStore(t *testing.T) {
	b, _, s := replaySession(t)
	sendReplay(t, b, `{"Message":"forget"}`, db.StatusDone)
	if ids, _ := shownParts(t, b); len(ids) != 0 || !b.canAck(s) {
		t.Fatalf("shown %q", ids)
	}
}

func TestReplayPromptWithoutTextKeepsItsPlace(t *testing.T) {
	b, opts, _ := replaySession(t)
	sendReplay(t, b, `{"Images":[{"url":"data:image/png;base64,aGk="}]}`, db.StatusDone)
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	ids, _ := shownParts(t, b)
	if !slices.Equal(ids, storedPartIDs(storedReplay(t, opts))) || ids[0] != fakeID+":acp:0:image:0" || ids[3] != fakeID+":acp:2:text" {
		t.Fatalf("shown %q", ids)
	}
}

func TestReplayAppliesTheModelToEachReopenedSession(t *testing.T) {
	b, opts, _ := replaySession(t)
	for range 2 {
		sendReplay(t, b, `{"Message":"hello","Model":"replayer/some-high"}`, db.StatusDone)
	}
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	data, err := os.ReadFile(filepath.Join(opts.Dir, "models"))
	if err != nil || string(data) != "some-high\nsome-high\n" {
		t.Fatalf("models = %q, %v", data, err)
	}
	call(t, b, http.MethodPost, replayPath+"/send", `{"Message":"hello","Model":"bad-model"}`, 500, nil)
	waitStatus(t, b, db.StatusError)
	if locked(opts) {
		t.Fatal("a rejected model kept the session open")
	}
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
}

// Another program can open a new session before its first turn, which still gets
// the model chosen at creation and Ocman's MCP server.
func TestReplayReleasesANewSessionUntilItsFirstTurn(t *testing.T) {
	opts := replayOptions(t)
	opts.MCP = acpexec.MCPConfig{Platform: "replayer", MCPAddr: "127.0.0.1:42", MCPTokenFile: mcpauth.TokenPath(t.TempDir())}
	if err := mcpauth.WritePrivateFile(opts.MCP.MCPTokenFile, []byte("test-token")); err != nil {
		t.Fatal(err)
	}
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	call(t, b, http.MethodPost, "/sessions", `{"creation":{"sessionId":"draft","model":"replayer/chosen"}}`, 200, nil)
	if locked(opts) {
		t.Fatal("a new session is still open")
	}
	child := b.get(fakeID).client
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
	if ids, _ := shownParts(t, b); !slices.Equal(ids, storedPartIDs(storedReplay(t, opts))) || ids[0] != fakeID+":acp:0:text" {
		t.Fatalf("shown %q", ids)
	}
	if b.get(fakeID).client != child {
		t.Fatal("the agent process was not kept for the first turn")
	}
	if data, err := os.ReadFile(filepath.Join(opts.Dir, "models")); err != nil || string(data) != "chosen\n" {
		t.Fatalf("models = %q, %v", data, err)
	}
	data, err := os.ReadFile(filepath.Join(opts.Dir, "load-servers"))
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(string(data), "\n")
	var servers []acp.McpServer
	if err := json.Unmarshal([]byte(first), &servers); err != nil || len(servers) != 1 || servers[0].Http == nil {
		t.Fatalf("first turn's servers = %s, %v", first, err)
	}
	headers := http.Header{}
	for _, h := range servers[0].Http.Headers {
		headers.Set(h.Name, h.Value)
	}
	if servers[0].Http.Url != "http://127.0.0.1:42/mcp" || headers.Get("Authorization") != "Bearer test-token" || headers.Get(mcpauth.CallerSessionHeader) != fakeID {
		t.Fatalf("first turn's server = %s", first)
	}
}

func TestReplayKeepsANewSessionThatCannotBeClosed(t *testing.T) {
	opts := replayOptions(t)
	b, stop := testBackend(t, opts)
	t.Cleanup(stop)
	fails := filepath.Join(opts.Dir, "close-fails")
	if err := os.WriteFile(fails, nil, 0600); err != nil {
		t.Fatal(err)
	}
	call(t, b, http.MethodPost, "/sessions", `{}`, 200, nil)
	if managed, err := ManagedSession(opts.StateDir, opts.Root, fakeID); err != nil || !managed {
		t.Fatalf("binding = %v, %v", managed, err)
	}
	waitClosed(t, b.get(fakeID).client) // ending the process releases the session
	for _, file := range []string{fails, filepath.Join(opts.Dir, "lock")} {
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
}

func TestReplayClosesTheSessionBeforeItsAgent(t *testing.T) {
	reopen := func(t *testing.T, b *backend, opts Options) {
		t.Helper()
		s := b.get(fakeID)
		if _, err := b.load(t.Context(), s, s.client, nil); err != nil || !locked(opts) {
			t.Fatalf("the session is not open: %v", err)
		}
	}
	t.Run("reaper", func(t *testing.T) {
		b, opts, s := replaySession(t)
		reopen(t, b, opts)
		b.mu.Lock()
		s.freshUntil = time.Time{}
		b.mu.Unlock()
		b.reapClients(time.Now().Add(2 * clientIdleTimeout))
		if locked(opts) || s.client != nil {
			t.Fatal("the reaper left the session open")
		}
		sendReplay(t, b, `{"Message":"hello"}`, db.StatusDone)
		if ids, _ := shownParts(t, b); ids[0] != fakeID+":acp:0:text" {
			t.Fatalf("shown %q", ids)
		}
	})
	t.Run("stop", func(t *testing.T) {
		opts := replayOptions(t)
		b, stop := testBackend(t, opts)
		call(t, b, http.MethodPost, "/sessions", `{}`, 200, nil)
		reopen(t, b, opts)
		stop()
		if locked(opts) {
			t.Fatal("stopping left the session open")
		}
	})
}

func TestReplayAgentThatCannotBePreparedIsStopped(t *testing.T) {
	opts := replayOptions(t)
	var child *acpexec.Client
	opts.Agent.Prepare = func(_ context.Context, c *acpexec.Client) error { child = c; return errors.New("not signed in") }
	b, stop := testBackend(t, opts)
	defer stop()
	call(t, b, http.MethodPost, "/sessions", `{}`, 500, nil)
	waitClosed(t, child)
}

func TestReplayShortensOversizedTools(t *testing.T) {
	s := &session{id: fakeID}
	huge := strings.Repeat("x", maxLiveImageBytes)
	tool := func(input, output string) map[string]any {
		return map[string]any{"type": "tool", "state": map[string]any{"input": map[string]any{"content": input}, "output": output}}
	}
	for name, data := range map[string]map[string]any{"output": tool("", huge), "input": tool(huge, "")} {
		p := dataPart(s, "m", "p", data)
		if p == nil || len(p.whole.Properties) > 2*maxShownOutput {
			t.Fatalf("%s was not shortened", name)
		}
	}
	if dataPart(s, "m", "p", map[string]any{"type": "file", "url": huge}) != nil {
		t.Fatal("an oversized image is shown live")
	}
}

// The kept cost must equal a full recount, even when a rune is split over chunks.
func TestReplayKeepsTheCostOfStreamedText(t *testing.T) {
	b, _, s := replaySession(t)
	tr := beginTestTurn(t, b, s, "replay-live")
	b.mu.Lock()
	s.view = []messageView{{id: b.userID(s, tr), role: "user", text: "hi", stable: true}}
	b.mu.Unlock()
	check := func() {
		t.Helper()
		total := 0
		for _, m := range s.view {
			for _, p := range m.parts {
				if want := jsonStringSize(p.text); p.textCost != want {
					t.Fatalf("cost of %d bytes = %d, want %d", len(p.text), p.textCost, want)
				}
			}
			total += m.cost(s)
		}
		if s.cost.live != total {
			t.Fatalf("live cost = %d, want %d", s.cost.live, total)
		}
	}
	chunks := []string{" ", "plain", "<a href=\"x\">&\\\n\x01", "\u2028é漢🙂", "\xf0\x9f", "\x99", "\x82", "\xe6", "\xbc\xa2", "\xe2\x80", "\xa8", "\xf0\x9f", "cut", "\x80\x80\x80\x80", "\xff"}
	for range 20 {
		for _, kind := range []string{"reasoning", "text"} {
			for range 5 {
				for _, text := range chunks {
					if err := b.replayText(s, tr, kind, text, nil); err != nil {
						t.Fatal(err)
					}
					check()
				}
			}
		}
	}
	if parts := s.view[len(s.view)-1].parts; len(parts) != 40 {
		t.Fatalf("%d parts", len(parts))
	}
	// A refused chunk leaves the cost as it was.
	b.mu.Lock()
	retained := s.cost.retained
	s.cost.retained = maxSnapshotBytes
	b.mu.Unlock()
	if err := b.replayText(s, tr, "text", "refused", nil); !errors.Is(err, errSnapshotBudget) {
		t.Fatalf("text over the snapshot budget: %v", err)
	}
	check()
	b.mu.Lock()
	s.cost.retained = retained
	b.mu.Unlock()
	if err := b.replayText(s, tr, "text", "accepted", nil); err != nil {
		t.Fatal(err)
	}
	check()
}

// A view that no longer fits a snapshot fails a turn on text, but only hides a
// tool, which ingestion still stores.
func TestReplayHonorsLiveLimits(t *testing.T) {
	b, _, s := replaySession(t)
	tr := beginTestTurn(t, b, s, "replay-live")
	tr.prompted = true
	b.mu.Lock()
	s.view = []messageView{{id: b.userID(s, tr), role: "user", text: "hi", stable: true}}
	b.mu.Unlock()
	chunk := func(text string) acp.SessionUpdate { return acp.UpdateAgentMessageText(text) }
	if err := b.replayUpdate(s, tr, chunk(strings.Repeat("x", maxTextBytes+1))); err == nil {
		t.Fatal("accepted text over the streaming limit")
	}
	b.mu.Lock()
	s.retained = []settledTurn{{prefix: "old", settled: time.Now(), view: []messageView{{id: "old", role: "assistant", stable: true, text: strings.Repeat("x", maxSnapshotBytes)}}}}
	s.cost.turn = nil
	b.mu.Unlock()
	if err := b.replayUpdate(s, tr, chunk("text")); !errors.Is(err, errSnapshotBudget) {
		t.Fatalf("text over the snapshot budget: %v", err)
	}
	if err := b.replayUpdate(s, tr, acp.StartToolCall("call", "Run")); err != nil || len(s.view) != 1 {
		t.Fatalf("tool over the snapshot budget: %v, %d messages", err, len(s.view))
	}
	b.mu.Lock()
	s.retained, s.cost.turn = nil, nil
	for i := len(s.view); i < maxMessagesPerTurn; i++ {
		s.view = append(s.view, messageView{role: "user", stable: true})
	}
	b.mu.Unlock()
	if err := b.replayUpdate(s, tr, chunk("text")); err == nil {
		t.Fatal("accepted too many messages")
	}
	if err := b.replayUpdate(s, tr, acp.StartToolCall("call", "Run")); err == nil {
		t.Fatal("accepted too many messages")
	}
}
