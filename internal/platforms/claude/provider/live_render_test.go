package claudeprovider

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/claude/provider/claudetest"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// liveParts returns every streamed part as last published, by part id.
func liveParts(got *seen) map[string]map[string]any {
	got.mu.Lock()
	defer got.mu.Unlock()
	parts := map[string]map[string]any{}
	for _, e := range got.events {
		var p struct {
			Part   map[string]any `json:"part"`
			PartID string         `json:"partID"`
			Delta  string         `json:"delta"`
		}
		_ = json.Unmarshal(e.Properties, &p)
		switch e.Type {
		case "message.part.updated":
			parts[p.Part["id"].(string)] = p.Part
		case "message.part.delta":
			parts[p.PartID]["text"] = parts[p.PartID]["text"].(string) + p.Delta
		}
	}
	return parts
}

func TestLiveImageResizeNoteIsNotAUserMessage(t *testing.T) {
	fixture := filepath.Join(t.TempDir(), "image-note.jsonl")
	if err := os.WriteFile(fixture, []byte(`{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"assistant","message":{"id":"reply","content":[{"type":"tool_use","id":"call","name":"Read","input":{}}]}}}
{"direction":"stdout","message":{"type":"user","uuid":"result","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"aW1hZ2U="}}]}]}}}
{"direction":"stdout","message":{"type":"user","uuid":"resize-note","isSynthetic":true,"message":{"role":"user","content":"[Image: original 3220x2084, displayed at 2380x1540. Multiply coordinates by 1.35 to map to original image.]"}}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false}}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	h, got := promptHarness(t, fixture, nil)
	h.turn(t, h.create(t), 1)
	if _, leaked := liveCompleted(got)["resize-note"]; leaked {
		t.Fatal("resize note was published as a user message")
	}
	for _, part := range liveParts(got) {
		if part["callID"] == "call" && part["state"].(map[string]any)["status"] == "completed" {
			return
		}
	}
	t.Fatal("image tool result was not published")
}

// Forwarded subagent lines (parent_tool_use_id set) stream into the child
// session linked to the spawning Agent call, never into the parent (FR-3).
func TestLiveSubagentStaysUnderTask(t *testing.T) {
	h, got := promptHarness(t, claudetest.Fixture("subagent.jsonl"), func(h *liveHarness, e providerprotocol.Event) {
		if e.Type == "permission.asked" {
			var p platforms.LivePrompt
			_ = json.Unmarshal(e.Properties, &p)
			go func() {
				_ = h.adapter.RespondPermission(context.Background(), platforms.RespondPermissionRequest{SessionID: p["sessionID"].(string), PermissionID: p["id"].(string), Reply: "once"})
			}()
		}
	})
	id := h.create(t)
	h.turn(t, id, 1)
	const child = "agent-a000000000000000d"
	var task, childText, childBash map[string]any
	for _, p := range liveParts(got) {
		switch {
		case p["callID"] == "toolu_spike0010":
			task = p
		case p["sessionID"] == id && (p["callID"] == "toolu_spike0018" || p["text"] == "SUBAGENT_DONE"):
			t.Fatalf("subagent part leaked into the parent: %+v", p)
		case p["sessionID"] == child && p["text"] == "SUBAGENT_DONE":
			childText = p
		case p["sessionID"] == child && p["callID"] == "toolu_spike0018":
			childBash = p
		}
	}
	if task == nil || task["sessionID"] != id || task["tool"] != "task" {
		t.Fatalf("task part = %+v", task)
	}
	state := task["state"].(map[string]any)
	if state["metadata"].(map[string]any)["sessionId"] != child || state["status"] != "completed" {
		t.Fatalf("task state = %+v", state)
	}
	if childText == nil || childBash == nil || childBash["state"].(map[string]any)["status"] != "completed" {
		t.Fatalf("child parts: text=%+v bash=%+v", childText, childBash)
	}
	if len(h.live.snapshot(child)) == 0 {
		t.Fatal("child session has no live view")
	}
	// The child's events end with the turn: acknowledged and dropped
	// like the parent's, never replayed after a dashboard restart.
	waitFor(t, "child idle", func() bool { _, _, n := h.events.get(child); return n == 1 })
	for _, sid := range []string{id, child} {
		waitFor(t, "turn dropped after acknowledgment", func() bool { return len(h.retained(t, sid)) == 0 })
	}
}

// Token deltas upsert the same part ids the stored transcript converts to,
// and the final text agrees with the streamed one.
func TestPartialStreamAgreesWithStoredParts(t *testing.T) {
	rows := []string{
		`{"direction":"stdin","message":{"type":"user"}}`,
		`{"direction":"stdout","message":{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"message_start","message":{"id":"msg_p","model":"haiku"}}}}`,
		`{"direction":"stdout","message":{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}}}`,
		`{"direction":"stdout","message":{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hmm"}}}}`,
		`{"direction":"stdout","message":{"type":"assistant","parent_tool_use_id":null,"message":{"id":"msg_p","model":"haiku","content":[{"type":"thinking","thinking":"hmm","signature":"s"}]}}}`,
		`{"direction":"stdout","message":{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}}}`,
		`{"direction":"stdout","message":{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"SPIKE"}}}}`,
		`{"direction":"wait","message":"$HOLD"}`,
		`{"direction":"stdout","message":{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"_OK"}}}}`,
		`{"direction":"stdout","message":{"type":"assistant","parent_tool_use_id":null,"message":{"id":"msg_p","model":"haiku","stop_reason":"end_turn","content":[{"type":"text","text":"SPIKE_OK"}]}}}`,
		`{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false}}`,
	}
	hold := filepath.Join(t.TempDir(), "hold")
	fixturePath := filepath.Join(t.TempDir(), "partial.jsonl")
	if err := os.WriteFile(fixturePath, []byte(strings.ReplaceAll(strings.Join(rows, "\n")+"\n", "$HOLD", hold)), 0o600); err != nil {
		t.Fatal(err)
	}
	h, got := promptHarness(t, fixturePath, nil)
	id := h.create(t)
	if err := h.adapter.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "go"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first token", func() bool { return liveParts(got)["prt_msg_p_0001"]["text"] == "SPIKE" })
	if p := liveParts(got)["prt_msg_p_0000"]; p["type"] != "reasoning" || p["text"] != "hmm" {
		t.Fatalf("streamed thinking = %+v", p)
	}
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "turn idle", func() bool { _, _, n := h.events.get(id); return n == 1 })

	// The stored transcript of the same message converts to the same parts.
	c := &Converter{SessionID: id}
	c.Add([]byte(`{"type":"assistant","timestamp":"2026-10-05T10:00:00Z","message":{"id":"msg_p","model":"haiku","content":[{"type":"thinking","thinking":"hmm","signature":"s"}]}}`))
	c.Add([]byte(`{"type":"assistant","timestamp":"2026-10-05T10:00:01Z","message":{"id":"msg_p","model":"haiku","stop_reason":"end_turn","content":[{"type":"text","text":"SPIKE_OK"}]}}`))
	c.Finish()
	live := liveParts(got)
	if len(c.Parts) != 2 {
		t.Fatalf("stored parts = %+v", c.Parts)
	}
	for _, stored := range c.Parts {
		var want map[string]any
		_ = json.Unmarshal(stored.Data, &want)
		if have := live[stored.ID]; have == nil || have["type"] != want["type"] || have["text"] != want["text"] {
			t.Fatalf("part %s: live %+v, stored %+v", stored.ID, have, want)
		}
	}
}

// liveCompleted returns the last upsert of each message's time.completed.
func liveCompleted(got *seen) map[string]any {
	got.mu.Lock()
	defer got.mu.Unlock()
	completed := map[string]any{}
	for _, e := range got.events {
		if e.Type != "message.updated" {
			continue
		}
		var m struct {
			Info struct {
				ID   string         `json:"id"`
				Time map[string]any `json:"time"`
			} `json:"info"`
		}
		_ = json.Unmarshal(e.Properties, &m)
		completed[m.Info.ID] = m.Info.Time["completed"]
	}
	return completed
}

// The directory catalog lists the commands the CLI's own initialize reports
// in that directory with ocman's plugin loaded; a skill a session's init
// named is offered as a skill.
func TestDirectoryCatalogFromCLI(t *testing.T) {
	commands := `{"subtype":"success","request_id":"ocman-initialize","response":{"commands":[` +
		`{"name":"review","description":"Review the diff","argumentHint":"[pr]"},` +
		`{"name":"ocman:ocman-sessions","description":"ocman sessions","argumentHint":""},"compact",` +
		`{"name":"ocman:ocman-routines","description":"ocman routines"},{"name":"user-skill"}],` +
		`"agents":[{"name":"reviewer","description":"Reviews code","model":"sonnet"},"explorer"]}}`
	// ocman's plugin and the user's own skills are skills before any
	// session in the directory reported its init line.
	plugin, err := WritePlugin(t.TempDir(), map[string][]byte{"ocman-routines": []byte("skill")}, "")
	if err != nil {
		t.Fatal(err)
	}
	config := fixture(t)
	if err := os.MkdirAll(filepath.Join(config, "skills", "user-skill"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "skills", "user-skill", "SKILL.md"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h := serveLive(t, initFixture(t, commands), func(o *Options) { o.PluginDir, o.ConfigDir = plugin, config })
	cwds := filepath.Join(t.TempDir(), "cwd.log")
	t.Setenv("FAKE_CLAUDE_CWD_LOG", cwds)
	h.live.system(&proc{dir: h.dir}, []byte(`{"type":"system","subtype":"init","skills":["ocman:ocman-sessions"],"slash_commands":["review","context"]}`))
	cat, err := h.adapter.LiveDirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{Directory: h.dir})
	if err != nil {
		t.Fatal(err)
	}
	want := []platforms.SlashCommandEntry{{Name: "review", Description: "Review the diff", Source: "command"},
		{Name: "ocman:ocman-sessions", Description: "ocman sessions", Source: "skill"}, {Name: "compact", Source: "command"},
		{Name: "ocman:ocman-routines", Description: "ocman routines", Source: "skill"}, {Name: "user-skill", Source: "skill"}, {Name: "context", Source: "command"}}
	if len(cat.Models.Models) != 3 || len(cat.Commands) != len(want) {
		t.Fatalf("catalog = %+v", cat)
	}
	for i := range want {
		if cat.Commands[i] != want[i] {
			t.Fatalf("command %d = %+v, want %+v", i, cat.Commands[i], want[i])
		}
	}
	if len(cat.Agents) != 2 || cat.Agents[0] != (platforms.AgentCatalogEntry{Name: "reviewer", Description: "Reviews code", Model: "sonnet", Mode: "subagent", Kind: "subagent"}) ||
		cat.Agents[1].Name != "explorer" || cat.Agents[1].Mode != "subagent" {
		t.Fatalf("agents = %+v", cat.Agents)
	}
	if args := h.launchArgs(t); !strings.Contains(strings.Join(args, " "), "--plugin-dir "+plugin) || strings.Contains(strings.Join(args, " "), "--session-id") {
		t.Fatalf("initialize args = %q", args)
	}
	if _, err := h.adapter.LiveDirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{Directory: h.dir}); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(must(os.ReadFile(cwds)))); got != h.dir && !strings.HasSuffix(got, h.dir) || strings.Count(got, "\n") != 0 {
		t.Fatalf("initialize ran in %q; want once in %s (cached)", got, h.dir)
	}

	// A CLI that cannot answer leaves commands empty; models stay.
	t.Setenv("FAKE_CLAUDE_FIXTURE", claudetest.Fixture("plain.jsonl"))
	cat, err = h.adapter.LiveDirectoryCatalog(t.Context(), platforms.DirectoryCatalogRequest{Directory: t.TempDir()})
	if err != nil || len(cat.Commands) != 0 || len(cat.Models.Models) != 3 {
		t.Fatalf("fallback catalog = %+v %v", cat, err)
	}
}

// A child that dies during its first turn has already started the session's
// transcript (the CLI echoed the input), so the respawn resumes it instead of
// reusing --session-id for a transcript that exists.
func TestFirstTurnCrashResumes(t *testing.T) {
	fixturePath := filepath.Join(t.TempDir(), "crash.jsonl")
	rows := `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"user","isReplay":true,"uuid":"$input:1","parent_tool_use_id":null,"message":{"role":"user","content":"go"}}}
{"direction":"exit","message":1}
`
	if err := os.WriteFile(fixturePath, []byte(rows), 0o600); err != nil {
		t.Fatal(err)
	}
	h := startLive(t, fixturePath, nil)
	id := h.create(t)
	for i := 1; i <= 2; i++ {
		if err := h.adapter.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "go"}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "crashed turn idle", func() bool { _, _, n := h.events.get(id); return n == i })
	}
	if args := strings.Join(h.launchArgs(t), " "); !strings.Contains(args, "--resume "+id) || strings.Contains(args, "--session-id") {
		t.Fatalf("respawn args = %q", args)
	}
}

// A rename during a running turn shows at once but is written to the
// transcript only after the turn, never interleaved with the CLI's writes.
func TestRenameDuringTurnWaitsForIdle(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "hold")
	t.Setenv("FAKE_CLAUDE_HOLD", hold)
	h := startLive(t, claudetest.Fixture("plain.jsonl"), nil)
	id := h.create(t)
	if err := h.adapter.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "hi"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "running turn", func() bool { h.live.mu.Lock(); defer h.live.mu.Unlock(); return h.live.procs[id] != nil })
	path := filepath.Join(h.live.opts.ConfigDir, "projects", "-live", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","cwd":"` + h.dir + `","sessionId":"` + id + `","uuid":"u1","timestamp":"2026-10-05T10:00:00Z","message":{"role":"user","content":"first prompt"}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := h.live.idx.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	history := &HistoryReader{index: h.live.idx, live: h.live}
	_, cursor, err := history.Delta(t.Context(), id, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.adapter.RenameSession(t.Context(), platforms.RenameSessionRequest{SessionID: id, Title: "Renamed"}); err != nil {
		t.Fatal(err)
	}
	// Imports during the turn carry the title, and do not skip it because the
	// transcript itself is unchanged.
	snapshot, renamed, err := history.Delta(t.Context(), id, cursor)
	if err != nil || snapshot.Session.Title != "Renamed" || renamed == cursor {
		t.Fatalf("pending title missing from history: %+v, cursor changed = %v, %v", snapshot, renamed != cursor, err)
	}
	if strings.Contains(string(must(os.ReadFile(path))), "custom-title") {
		t.Fatal("rename wrote the transcript while the CLI was writing it")
	}
	if s, err := h.adapter.Sessions(t.Context(), h.dir, 0); err != nil || len(s) != 1 || s[0].Title != "Renamed" {
		t.Fatalf("sessions = %+v %v", s, err)
	}
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "turn idle", func() bool { _, _, n := h.events.get(id); return n == 1 })
	waitFor(t, "title written", func() bool { return strings.Contains(string(must(os.ReadFile(path))), `"customTitle":"Renamed"`) })
	if o, _ := h.live.ownedSession(id); o.TitlePending {
		t.Fatal("title still pending after it was written")
	}
}

func TestLiveCompactionSummaryPublishesAsCompactionMarker(t *testing.T) {
	cases := []struct {
		name  string
		lines string
		text  string
	}{
		{
			name: "boundary and synthetic summary",
			lines: `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"assistant","message":{"id":"msg_A","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}}
{"direction":"stdout","message":{"type":"user","uuid":"r1","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}}
{"direction":"stdout","message":{"type":"system","subtype":"compact_boundary","uuid":"b1","compact_metadata":{"trigger":"auto","pre_tokens":150000}}}
{"direction":"stdout","message":{"type":"user","uuid":"s1","isSynthetic":true,"parent_tool_use_id":null,"message":{"role":"user","content":"This session is being continued from a previous conversation that ran out of context."}}}
{"direction":"stdout","message":{"type":"assistant","message":{"id":"msg_B","content":[{"type":"text","text":"Continuing."}]}}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false}}
`,
			text: "This session is being continued from a previous conversation that ran out of context.",
		},
		{
			name: "boundary without synthetic flag",
			lines: `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"system","subtype":"compact_boundary","uuid":"b1","compact_metadata":{"trigger":"manual","pre_tokens":150000}}}
{"direction":"stdout","message":{"type":"user","uuid":"s1","parent_tool_use_id":null,"message":{"role":"user","content":"Summarized earlier context."}}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false}}
`,
			text: "Summarized earlier context.",
		},
		{
			name: "synthetic summary without boundary",
			lines: `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"user","uuid":"s1","isSynthetic":true,"parent_tool_use_id":null,"message":{"role":"user","content":[{"type":"text","text":"This session is being continued from a previous conversation that ran out of context."}]}}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false}}
`,
			text: "This session is being continued from a previous conversation that ran out of context.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := filepath.Join(t.TempDir(), "compaction.jsonl")
			if err := os.WriteFile(fixture, []byte(tc.lines), 0o600); err != nil {
				t.Fatal(err)
			}
			h, got := promptHarness(t, fixture, nil)
			h.turn(t, h.create(t), 1)
			got.mu.Lock()
			events := append([]providerprotocol.Event(nil), got.events...)
			got.mu.Unlock()
			var seen int
			for _, e := range events {
				if e.Type != "message.updated" {
					continue
				}
				var p struct {
					Info map[string]any `json:"info"`
				}
				if err := json.Unmarshal(e.Properties, &p); err != nil {
					t.Fatal(err)
				}
				if p.Info["id"] != "s1" {
					continue
				}
				seen++
				if p.Info["role"] != "assistant" || p.Info["summary"] != true || p.Info["agent"] != "compaction" || p.Info["mode"] != "compaction" || p.Info["finish"] != "stop" {
					t.Fatalf("live compaction message.updated #%d = %v", seen, p.Info)
				}
				tm, _ := p.Info["time"].(map[string]any)
				if tm["completed"] == nil {
					t.Fatalf("live compaction message.updated #%d missing time.completed: %v", seen, p.Info)
				}
			}
			if seen == 0 {
				t.Fatal("compaction message was never published")
			}
			part := liveParts(got)[partID("s1", 0)]
			if part == nil || part["type"] != "text" || part["text"] != tc.text {
				t.Fatalf("live compaction part = %v", part)
			}
		})
	}
}

func TestLiveReplayAfterCompactBoundaryRemainsUserMessage(t *testing.T) {
	fixture := filepath.Join(t.TempDir(), "replay-after-boundary.jsonl")
	lines := `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"system","subtype":"compact_boundary","uuid":"b1","compact_metadata":{"trigger":"auto","pre_tokens":150000}}}
{"direction":"stdout","message":{"type":"user","isReplay":true,"uuid":"$input:1","parent_tool_use_id":null,"message":{"role":"user","content":"Follow-up prompt"}}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false}}
`
	if err := os.WriteFile(fixture, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	h, got := promptHarness(t, fixture, nil)
	h.turn(t, h.create(t), 1)
	got.mu.Lock()
	events := append([]providerprotocol.Event(nil), got.events...)
	got.mu.Unlock()
	for _, e := range events {
		if e.Type != "message.updated" {
			continue
		}
		var p struct {
			Info map[string]any `json:"info"`
		}
		if err := json.Unmarshal(e.Properties, &p); err != nil {
			t.Fatal(err)
		}
		if p.Info["role"] == "user" {
			return
		}
		if p.Info["agent"] == "compaction" {
			t.Fatalf("replayed user prompt misclassified as compaction: %v", p.Info)
		}
	}
	t.Fatal("replayed user message was not published")
}
