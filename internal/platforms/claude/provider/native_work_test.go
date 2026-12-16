package claudeprovider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
)

func stopHookRow(id, crons string) string {
	input := `{"hook_event_name":"Stop","stop_hook_active":false`
	if crons != "" {
		input += `,"session_crons":` + crons
	}
	return fmt.Sprintf(`{"direction":"stdout","message":{"type":"control_request","request_id":%q,"request":{"subtype":"hook_callback","callback_id":"ocman-session-schedules","input":%s}}}}
{"direction":"stdin","message":{"type":"control_response","response":{"request_id":%q}}}`, id, input, id)
}

func (h *liveHarness) schedulesReported(id string) bool {
	h.live.mu.Lock()
	defer h.live.mu.Unlock()
	p := h.live.procs[id]
	return p != nil && p.schedulesKnown
}

// Claude reports its session schedules to the Stop hook. A schedule tool
// call invalidates the last report until the next turn end, and stopping
// ends only that session's process.
func TestNativeWorkListsReportedSchedulesAndStopsTheProcess(t *testing.T) {
	gates := t.TempDir()
	reported, changed := filepath.Join(gates, "reported"), filepath.Join(gates, "changed")
	crons := `[{"id":"a1b2c3d4","schedule":"*/5 * * * *","recurring":true,"prompt":"check the deploy"},` +
		`{"id":"wake0001","schedule":"30 14 15 12 *","recurring":false,"prompt":"<<autonomous-loop-dynamic>>"}]`
	fixture := writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
`+stopHookRow("stop-1", "[]")+`
{"direction":"wait","message":"`+reported+`"}
{"direction":"stdout","message":{"type":"assistant","message":{"id":"msg_cron","role":"assistant","content":[{"type":"tool_use","id":"call-1","name":"CronCreate","input":{"cron":"*/5 * * * *","prompt":"check the deploy","recurring":true}}]},"parent_tool_use_id":null}}
{"direction":"wait","message":"`+changed+`"}
`+stopHookRow("stop-2", crons)+`
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":"done"}}
{"direction":"stdin","message":{"type":"user"}}`)
	t.Setenv("FAKE_CLAUDE_STDIN", filepath.Join(t.TempDir(), "stdin.jsonl"))
	h := startLive(t, fixture, func(o *Options) { o.IdleTimeout = time.Hour })
	if !h.adapter.Hello().Capabilities.NativeWork {
		t.Fatal("supervisor does not advertise native work")
	}
	id := h.create(t)
	if work, err := h.adapter.NativeWork(t.Context(), id); err != nil || len(work) != 0 {
		t.Fatalf("session without a process = %+v %v", work, err)
	}
	if err := h.adapter.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "go"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first Stop report", func() bool { return h.schedulesReported(id) })
	if work, err := h.adapter.NativeWork(t.Context(), id); err != nil || len(work) != 0 {
		t.Fatalf("reported no schedules = %+v %v", work, err)
	}
	if err := os.WriteFile(reported, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "schedule tool invalidates the report", func() bool { return !h.schedulesReported(id) })
	work, err := h.adapter.NativeWork(t.Context(), id)
	if err != nil || len(work) != 1 || !isProcessWork(work[0].ID) || work[0].Kind != "loop" {
		t.Fatalf("changed schedules = %+v %v", work, err)
	}
	if err := os.WriteFile(changed, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "turn idle", func() bool { _, _, n := h.events.get(id); return n == 1 })
	work, err = h.adapter.NativeWork(t.Context(), id)
	want := []platforms.NativeWork{
		{ID: "cron:a1b2c3d4", Kind: "schedule", Description: "Claude Code scheduled prompt: check the deploy", When: "cron */5 * * * *, recurring"},
		{ID: "cron:wake0001", Kind: "timer", Description: scheduleDescription("<<autonomous-loop-dynamic>>"), When: "cron 30 14 15 12 *, once"},
	}
	if err != nil || !slices.Equal(work, want) {
		t.Fatalf("reported schedules = %+v %v", work, err)
	}
	log := stdinLog(t)
	if !strings.Contains(log, `"hookCallbackIds":["ocman-session-schedules"]`) || !strings.Contains(log, `"request_id":"stop-2","response":{}`) {
		t.Fatalf("Stop hook not registered or answered:\n%s", log)
	}

	// Work that already ended is not a reason to stop the process.
	if err := h.adapter.StopNativeWork(t.Context(), id, []string{"cron:gone"}); err != nil {
		t.Fatal(err)
	}
	h.live.mu.Lock()
	p := h.live.procs[id]
	h.live.mu.Unlock()
	if p == nil {
		t.Fatal("stopping ended work stopped the process")
	}
	if err := h.adapter.StopNativeWork(t.Context(), id, []string{"cron:a1b2c3d4"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
	default:
		t.Fatal("stop returned while the process still ran")
	}
	if work, err := h.adapter.NativeWork(t.Context(), id); err != nil || len(work) != 0 {
		t.Fatalf("after stop = %+v %v", work, err)
	}
	if err := h.adapter.StopNativeWork(t.Context(), id, []string{"cron:a1b2c3d4"}); err != nil {
		t.Fatalf("stopping again = %v", err)
	}
}

// A CLI that omits session_crons cannot account for its schedules, so its
// running process is listed as one item.
func TestNativeWorkWithoutReportedSchedulesListsTheProcess(t *testing.T) {
	fixture := writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
`+stopHookRow("stop-1", "")+`
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":"done"}}
{"direction":"stdin","message":{"type":"user"}}`)
	t.Setenv("FAKE_CLAUDE_STDIN", filepath.Join(t.TempDir(), "stdin.jsonl"))
	h := startLive(t, fixture, func(o *Options) { o.IdleTimeout = time.Hour })
	id := h.create(t)
	if err := h.adapter.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "go"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "turn idle", func() bool { _, _, n := h.events.get(id); return n == 1 })
	if !strings.Contains(stdinLog(t), `"request_id":"stop-1","response":{}`) {
		t.Fatal("Stop hook unanswered")
	}
	work, err := h.adapter.NativeWork(t.Context(), id)
	if err != nil || len(work) != 1 || !isProcessWork(work[0].ID) {
		t.Fatalf("unreported schedules = %+v %v", work, err)
	}
	if err := h.adapter.StopNativeWork(t.Context(), id, []string{work[0].ID}); err != nil {
		t.Fatal(err)
	}
	h.live.mu.Lock()
	defer h.live.mu.Unlock()
	if h.live.procs[id] != nil {
		t.Fatal("process still listed after stop")
	}
}

func TestStopNativeWorkWithoutProcess(t *testing.T) {
	h := serveLive(t, writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}`), nil)
	if err := h.adapter.StopNativeWork(t.Context(), "missing", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.adapter.StopNativeWork(t.Context(), "missing", []string{processWorkID + ":1"}); err != nil {
		t.Fatalf("stopping a session without a process = %v", err)
	}
}

func TestScheduleDescriptions(t *testing.T) {
	for prompt, want := range map[string]string{
		"<<autonomous-loop-dynamic>>": "Self-paced",
		"<<autonomous-loop>>":         "built-in maintenance prompt",
		"ping the build":              "Claude Code scheduled prompt: ping the build",
	} {
		if got := scheduleDescription(prompt); !strings.Contains(got, want) {
			t.Errorf("%q = %q", prompt, got)
		}
	}
}

// A stop whose wait is cancelled leaves the child exiting outside the
// reusable pool. Until it is reaped it is still listed, and a retried stop
// waits for that same child instead of reading its absence as proof.
func TestNativeWorkKeepsARetiringChildUntilItExits(t *testing.T) {
	exit := filepath.Join(t.TempDir(), "exit")
	fixture := writeFixture(t, `{"direction":"stdin","message":{"type":"user"}}
{"direction":"stdout","message":{"type":"result","subtype":"success","is_error":false,"result":"done"}}
{"direction":"wait","message":"`+exit+`"}`)
	h := startLive(t, fixture, func(o *Options) { o.IdleTimeout = time.Hour })
	id := h.create(t)
	if err := h.adapter.SendMessage(t.Context(), platforms.SendMessageRequest{SessionID: id, Message: "go"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "turn idle", func() bool { _, _, n := h.events.get(id); return n == 1 })
	h.live.mu.Lock()
	p := h.live.procs[id]
	h.live.mu.Unlock()
	if p == nil {
		t.Fatal("no running child")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := h.live.stopNativeWork(cancelled, id, []string{processWork(p)}); err == nil {
		t.Fatal("cancelled stop reported the child gone")
	}
	work, err := h.adapter.NativeWork(t.Context(), id)
	if err != nil || len(work) != 1 || !isProcessWork(work[0].ID) {
		t.Fatalf("exiting child = %+v %v", work, err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- h.adapter.StopNativeWork(t.Context(), id, []string{work[0].ID}) }()
	select {
	case err := <-stopped:
		t.Fatalf("retried stop returned before the child exited: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if err := os.WriteFile(exit, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
	default:
		t.Fatal("retried stop returned while the child still ran")
	}
	if work, err := h.adapter.NativeWork(t.Context(), id); err != nil || len(work) != 0 {
		t.Fatalf("after exit = %+v %v", work, err)
	}
}

// A replacement child's reported schedules do not hide an earlier child of
// the session that is still exiting.
func TestNativeWorkListsAnExitingChildBesideItsReplacement(t *testing.T) {
	old := &proc{id: "s", done: make(chan struct{})}
	gone := &proc{id: "s", done: make(chan struct{})}
	close(gone.done)
	other := &proc{id: "other", done: make(chan struct{})}
	cur := &proc{id: "s", done: make(chan struct{}), schedulesKnown: true, schedules: []sessionCron{{ID: "c1", Schedule: "0 * * * *", Prompt: "tick"}}}
	l := &live{procs: map[string]*proc{"s": cur}, retiring: map[*proc]bool{old: true, gone: true, other: true}}
	work := l.nativeWork("s")
	if len(work) != 2 || work[0].ID != "cron:c1" || !isProcessWork(work[1].ID) {
		t.Fatalf("work = %+v", work)
	}
	delete(l.retiring, old)
	if work := l.nativeWork("s"); len(work) != 1 || work[0].ID != "cron:c1" {
		t.Fatalf("after exit = %+v", work)
	}
}

// A retried stop names the work of the child it stopped. That child keeps
// those IDs until it exits, and the retry waits for it without stopping the
// session's replacement child, even when both list the same process ID.
func TestRetriedStopWaitsForTheRetiringChildNotItsReplacement(t *testing.T) {
	for name, tc := range map[string]struct {
		old, cur *proc
		ids      []string
	}{
		"schedules": {
			old: &proc{id: "s", done: make(chan struct{}), schedulesKnown: true, schedules: []sessionCron{{ID: "c1", Schedule: "* * * * *"}}},
			cur: &proc{id: "s", done: make(chan struct{}), schedulesKnown: true, schedules: []sessionCron{{ID: "c2", Schedule: "* * * * *"}}},
			ids: []string{"cron:c1"},
		},
		"process": {
			old: &proc{id: "s", done: make(chan struct{}), seq: 1},
			cur: &proc{id: "s", done: make(chan struct{}), seq: 2},
			ids: []string{processWorkID + ":1"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			tc.old.stopIDs = tc.ids
			l := &live{procs: map[string]*proc{"s": tc.cur}, retiring: map[*proc]bool{tc.old: true}}
			work := l.nativeWork("s")
			if !slices.ContainsFunc(work, func(w platforms.NativeWork) bool { return w.ID == tc.ids[0] }) {
				t.Fatalf("retained IDs not listed: %+v", work)
			}
			cancelled, cancel := context.WithCancel(t.Context())
			cancel()
			if err := l.stopNativeWork(cancelled, "s", tc.ids); err == nil {
				t.Fatal("retry did not wait for the retiring child")
			}
			if l.procs["s"] != tc.cur {
				t.Fatal("retry stopped the replacement child")
			}
			close(tc.old.done)
			if err := l.stopNativeWork(t.Context(), "s", tc.ids); err != nil {
				t.Fatal(err)
			}
			if l.procs["s"] != tc.cur {
				t.Fatal("stop after exit stopped the replacement child")
			}
		})
	}
}

func isProcessWork(id string) bool { return strings.HasPrefix(id, processWorkID+":") }
