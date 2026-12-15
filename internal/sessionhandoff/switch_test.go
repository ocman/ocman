package sessionhandoff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// switchOn runs a switch as the message handler does and answers 200 when
// the caller may send.
func switchOn(m *Module, ctx context.Context, source, id, target, confirm string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	if _, _, ok := m.SwitchForSend(w, r, SwitchRequest{Source: source, ID: id, Target: target, Confirm: confirm}); ok {
		w.WriteHeader(http.StatusOK)
	}
	return w
}

// mutator records session mutations and applies them to the work fake.
type mutator struct {
	calls    []string
	work     *workFake
	abortErr error
	// onPermission runs after a permission is declined, before later stops.
	onPermission func()
}

func (m *mutator) record(call string) {
	m.calls = append(m.calls, call)
}

func (m *mutator) Abort(_ context.Context, platform string, req platforms.AbortRequest) error {
	m.record(fmt.Sprintf("abort %s %s %s", platform, req.SessionID, req.TaskID))
	if m.abortErr != nil {
		return m.abortErr
	}
	if m.work != nil {
		switch {
		case req.TaskID != "":
			m.work.tasks = slices.DeleteFunc(m.work.tasks, func(t db.BackgroundTask) bool { return t.ID == req.TaskID })
		case req.SessionID == m.work.child:
			m.work.childBusy = false
		default:
			m.work.status = db.StatusDone
		}
	}
	return nil
}

func (m *mutator) RespondPermission(_ context.Context, platform string, req platforms.RespondPermissionRequest) error {
	m.record(fmt.Sprintf("permission %s %s %s", platform, req.PermissionID, req.Reply))
	if m.work != nil {
		m.work.permissions = nil
	}
	if m.onPermission != nil {
		m.onPermission()
	}
	return nil
}

func (m *mutator) RejectQuestion(_ context.Context, platform string, req platforms.RejectQuestionRequest) error {
	m.record(fmt.Sprintf("question %s %s", platform, req.RequestID))
	if m.work != nil {
		m.work.questions = nil
	}
	return nil
}

func (m *mutator) SetPermissionRules(_ context.Context, platform string, req platforms.SetPermissionRulesRequest) error {
	m.record(fmt.Sprintf("rules %s %s %d", platform, req.SessionID, len(req.Rules)))
	return nil
}

// workFake is a source platform with a running turn, a pending permission, a
// busy subagent, a background task and native scheduled work.
type workFake struct {
	*historyFake
	child       string
	childBusy   bool
	permissions []platforms.LivePrompt
	questions   []platforms.LivePrompt
	tasks       []db.BackgroundTask
	native      []platforms.NativeWork
	stopped     []string
}

func (f *workFake) Session(ctx context.Context, id string, limit, offset int) (*platforms.SessionDetail, error) {
	d, err := f.historyFake.Session(ctx, id, limit, offset)
	if err != nil {
		return nil, err
	}
	child := db.Session{ID: f.child, Title: "review subagent", ParentID: id, Status: db.StatusDone}
	if f.childBusy {
		child.Status = db.StatusBusy
	}
	d.SessionTree = []db.Session{{ID: id}, child}
	return d, nil
}

func (f *workFake) ListPermissions(context.Context, string) ([]platforms.LivePrompt, error) {
	return f.permissions, nil
}

func (f *workFake) ListQuestions(context.Context, string) ([]platforms.LivePrompt, error) {
	return f.questions, nil
}

func (f *workFake) PermissionRules(context.Context, string) ([]platforms.PermissionRule, error) {
	return []platforms.PermissionRule{{Permission: "bash", Pattern: "*", Action: "allow"}}, nil
}

func (f *workFake) BackgroundTasks(context.Context, string) (*platforms.BackgroundSnapshot, error) {
	return &platforms.BackgroundSnapshot{Count: len(f.tasks), Tasks: slices.Clone(f.tasks)}, nil
}

func (f *workFake) SetBackgroundLifecycle(context.Context, platforms.SetBackgroundLifecycleRequest) error {
	return nil
}

func (f *workFake) NativeWork(context.Context, string) ([]platforms.NativeWork, error) {
	return f.native, nil
}

func (f *workFake) StopNativeWork(_ context.Context, _ string, ids []string) error {
	f.stopped = append(f.stopped, ids...)
	f.native = slices.DeleteFunc(f.native, func(w platforms.NativeWork) bool { return slices.Contains(ids, w.ID) })
	return nil
}

type switchFixture struct {
	m       *Module
	source  *workFake
	calls   *mutator
	store   *state.DB
	enabled []string
}

const (
	switchRoot  = "ocm_00000000-0000-4000-8000-000000000001"
	switchDest  = "ocm_00000000-0000-4000-8000-000000000002"
	switchChild = "ocm_00000000-0000-4000-8000-000000000003"
)

func newSwitchFixture(t *testing.T, caps platforms.Capabilities) *switchFixture {
	t.Helper()
	store, err := state.Open(statetest.Path(t), Schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	caps.Composer = true
	source := &workFake{
		historyFake: &historyFake{Fake: &platformtest.Fake{Name: "Codex", Caps: caps}, texts: []string{"build the thing"}, status: db.StatusBusy},
		child:       switchChild, childBusy: true,
		permissions: []platforms.LivePrompt{{"id": "perm-1", "permission": "bash"}},
		tasks:       []db.BackgroundTask{{ID: "task-1", Description: "npm run dev", Lifecycle: "service"}},
		native:      []platforms.NativeWork{{ID: "loop-1", Kind: "loop", Description: "check CI", When: "every 5m"}},
	}
	dest := &historyFake{Fake: &platformtest.Fake{Caps: platforms.Capabilities{Composer: true, PermissionRules: true}}}
	adapters := map[platforms.ID]platforms.Platform{"codex": source, "future": dest}
	f := &switchFixture{source: source, calls: &mutator{work: source}, store: store}
	f.m = &Module{settle: 50 * time.Millisecond, Deps: Deps{Store: store, Sessions: f.calls,
		Lookup: func(id platforms.ID) (platforms.Platform, bool) { p, ok := adapters[id]; return p, ok },
		Queued: func(context.Context, string, string) (bool, error) { return false, nil },
		Create: func(http.ResponseWriter, *http.Request, string, platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
			return &platforms.CreateSessionResponse{ID: switchDest}, nil
		},
		AutoApprove: func(_ context.Context, platform, id string, enabled *bool) (bool, bool, error) {
			if enabled != nil {
				f.enabled = append(f.enabled, fmt.Sprint(platform, id, *enabled))
				return *enabled, true, nil
			}
			return true, platform == "codex", nil
		}}}
	if err := store.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "q1", Platform: "codex", SessionID: switchRoot, Text: "then deploy"}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *switchFixture) queued(t *testing.T, platform, id string) []string {
	t.Helper()
	rows, err := f.store.ListQueuedMessages(t.Context(), platform, id)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, row := range rows {
		texts = append(texts, row.Text)
	}
	return texts
}

// Running work is listed for confirmation, and only the matching token stops
// it, moves Ocman's state and switches with a brief describing what stopped.
func TestSwitchStopsConfirmedWork(t *testing.T) {
	f := newSwitchFixture(t, platforms.Capabilities{Abort: true, BackgroundTaskStop: true, PermissionRules: true})
	w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", "")
	if w.Code != http.StatusConflict {
		t.Fatalf("unconfirmed switch: %d %s", w.Code, w.Body.String())
	}
	var confirm platforms.SwitchConfirmation
	if err := json.Unmarshal(w.Body.Bytes(), &confirm); err != nil || confirm.Code != platforms.SwitchConfirmCode || confirm.Token == "" {
		t.Fatalf("confirmation body %s: %v", w.Body.String(), err)
	}
	var kinds []string
	for _, item := range confirm.Items {
		kinds = append(kinds, item.Kind+"/"+item.Action)
	}
	want := []string{"queued/move", "permission/stop", "turn/stop", "subagent/stop", "service/stop", "loop/stop", "rules/move", "rules/move"}
	if !slices.Equal(kinds, want) {
		t.Fatalf("items = %v, want %v", kinds, want)
	}
	if w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", "stale"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), confirm.Token) {
		t.Fatalf("wrong token: %d %s", w.Code, w.Body.String())
	}
	if len(f.calls.calls) != 0 || len(f.source.stopped) != 0 {
		t.Fatalf("unconfirmed work stopped: %v %v", f.calls.calls, f.source.stopped)
	}

	if w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", confirm.Token); w.Code != http.StatusOK {
		t.Fatalf("confirmed switch: %d %s", w.Code, w.Body.String())
	}
	wantCalls := []string{
		"permission codex perm-1 reject",
		"abort codex " + switchRoot + " ",
		"abort codex " + switchChild + " ",
		"abort codex " + switchRoot + " task-1",
		"native codex " + switchRoot + " loop-1",
		"rules future " + switchDest + " 1",
	}
	if !slices.Equal(f.calls.calls, wantCalls) || !slices.Equal(f.source.stopped, []string{"loop-1"}) {
		t.Fatalf("calls = %q stopped %v", f.calls.calls, f.source.stopped)
	}
	if got := f.queued(t, "future", switchDest); !slices.Equal(got, []string{"then deploy"}) || len(f.queued(t, "codex", switchRoot)) != 0 {
		t.Fatalf("queue not moved: %v", got)
	}
	if !slices.Equal(f.enabled, []string{fmt.Sprint("future", switchDest, true)}) {
		t.Fatalf("auto-approve not copied: %v", f.enabled)
	}
	a, err := f.m.Active(t.Context(), switchRoot)
	if err != nil || a.Binding != switchDest {
		t.Fatalf("active %+v %v", a, err)
	}
	brief, request, ok := strings.Cut(strings.TrimPrefix(a.Pending, prefix), separator)
	if !ok || request != "" || !strings.HasPrefix(a.Pending, prefix) {
		t.Fatalf("envelope changed: %q", a.Pending)
	}
	for _, want := range []string{"build the thing", "Ocman stopped this work on Codex", "- turn: The response in progress", "- subagent: review subagent", "- service: npm run dev", "- loop: check CI (every 5m)", "interrupted", "working tree"} {
		if !strings.Contains(brief, want) {
			t.Errorf("brief lacks %q:\n%s", want, brief)
		}
	}
	if strings.Contains(brief, "then deploy") {
		t.Errorf("moved follow-up described as stopped:\n%s", brief)
	}
}

// Work the platform cannot stop refuses the switch before anything changes.
func TestSwitchFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		caps  platforms.Capabilities
		setup func(*switchFixture)
		want  int
		body  string
	}{
		{"task without stop", platforms.Capabilities{Abort: true}, nil, http.StatusConflict, "background service"},
		{"turn without abort", platforms.Capabilities{BackgroundTaskStop: true}, nil, http.StatusConflict, "running turn"},
		{"unlisted background work", platforms.Capabilities{Abort: true, BackgroundTaskStop: true}, func(f *switchFixture) {
			f.source.tasks = nil
			f.m.Lookup = func(id platforms.ID) (platforms.Platform, bool) {
				if id == "codex" {
					return countOnly{f.source.historyFake}, true
				}
				return &historyFake{Fake: &platformtest.Fake{Caps: platforms.Capabilities{Composer: true}}}, true
			}
		}, http.StatusServiceUnavailable, "background work"},
		{"rules the destination cannot hold", platforms.Capabilities{Abort: true, BackgroundTaskStop: true, PermissionRules: true}, func(f *switchFixture) {
			adapters := map[platforms.ID]platforms.Platform{"codex": f.source, "future": &historyFake{Fake: &platformtest.Fake{Caps: platforms.Capabilities{Composer: true}}}}
			f.m.Lookup = func(id platforms.ID) (platforms.Platform, bool) { p, ok := adapters[id]; return p, ok }
		}, http.StatusConflict, "permission rules"},
		{"native work unreadable", platforms.Capabilities{Abort: true, BackgroundTaskStop: true}, func(f *switchFixture) {
			adapters := map[platforms.ID]platforms.Platform{"codex": brokenWork{f.source}, "future": &historyFake{Fake: &platformtest.Fake{Caps: platforms.Capabilities{Composer: true}}}}
			f.m.Lookup = func(id platforms.ID) (platforms.Platform, bool) { p, ok := adapters[id]; return p, ok }
		}, http.StatusServiceUnavailable, "scheduled work"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSwitchFixture(t, tc.caps)
			if tc.setup != nil {
				tc.setup(f)
			}
			w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", "")
			if w.Code != tc.want || !strings.Contains(w.Body.String(), tc.body) {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			a, _ := f.m.Active(t.Context(), switchRoot)
			if a.Root != "" || len(f.calls.calls) != 0 || len(f.source.stopped) != 0 || len(f.queued(t, "codex", switchRoot)) != 1 {
				t.Fatalf("refused switch changed state: %+v %v %v", a, f.calls.calls, f.source.stopped)
			}
		})
	}
}

// Work that keeps running after the stop refuses the switch.
func TestSwitchVerifiesStoppedWork(t *testing.T) {
	f := newSwitchFixture(t, platforms.Capabilities{Abort: true, BackgroundTaskStop: true})
	f.calls.work = nil // stops report success but nothing ends
	w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", "")
	var confirm platforms.SwitchConfirmation
	_ = json.Unmarshal(w.Body.Bytes(), &confirm)
	w = switchOn(f.m, t.Context(), "codex", switchRoot, "future", confirm.Token)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "still reports") {
		t.Fatalf("unverified stop: %d %s", w.Code, w.Body.String())
	}
	if a, _ := f.m.Active(t.Context(), switchRoot); a.Root != "" || f.m.Switching(switchRoot) {
		t.Fatalf("unverified switch committed: %+v", a)
	}
}

// countOnly reports background work without a way to list it.
type countOnly struct{ *historyFake }

func (c countOnly) Session(ctx context.Context, id string, limit, offset int) (*platforms.SessionDetail, error) {
	d, err := c.historyFake.Session(ctx, id, limit, offset)
	if d != nil {
		d.Session.BackgroundTaskCount = 1
	}
	return d, err
}

type brokenWork struct{ *workFake }

func (brokenWork) NativeWork(context.Context, string) ([]platforms.NativeWork, error) {
	return nil, platforms.ErrUnsupported
}

// heldFake also holds follow-ups natively.
type heldFake struct {
	*workFake
	held      []platforms.NativeQueuedMessage
	cancelled []string
}

func (f *heldFake) NativeQueued(context.Context, string) ([]platforms.NativeQueuedMessage, error) {
	return f.held, nil
}

func (f *heldFake) CancelNativeQueued(_ context.Context, req platforms.CancelNativeQueuedRequest) error {
	f.cancelled = append(f.cancelled, req.ID)
	f.held = slices.DeleteFunc(f.held, func(m platforms.NativeQueuedMessage) bool { return m.ID == req.ID })
	return nil
}

// Follow-ups the platform holds drain first, so they move ahead of Ocman's.
// One with images cannot move and refuses the switch.
func TestSwitchCarriesPlatformQueue(t *testing.T) {
	for _, images := range []bool{false, true} {
		f := newSwitchFixture(t, platforms.Capabilities{Abort: true, BackgroundTaskStop: true})
		f.source.status, f.source.childBusy, f.source.tasks, f.source.native, f.source.permissions = db.StatusDone, false, nil, nil, nil
		source := &heldFake{workFake: f.source, held: []platforms.NativeQueuedMessage{{ID: "n1", Text: "held natively", HasImages: images}}}
		dest := &historyFake{Fake: &platformtest.Fake{Caps: platforms.Capabilities{Composer: true}}}
		f.m.Lookup = func(id platforms.ID) (platforms.Platform, bool) {
			if id == "codex" {
				return source, true
			}
			return dest, true
		}
		w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", "")
		if images {
			if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "images") || len(source.cancelled) != 0 {
				t.Fatalf("images: %d %s", w.Code, w.Body.String())
			}
			continue
		}
		var confirm platforms.SwitchConfirmation
		if err := json.Unmarshal(w.Body.Bytes(), &confirm); err != nil || len(confirm.Items) != 3 || confirm.Items[0].Description != "held natively" {
			t.Fatalf("inventory %s: %v", w.Body.String(), err)
		}
		if w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", confirm.Token); w.Code != http.StatusOK {
			t.Fatalf("switch: %d %s", w.Code, w.Body.String())
		}
		if got := f.queued(t, "future", switchDest); !slices.Equal(source.cancelled, []string{"n1"}) || !slices.Equal(got, []string{"held natively", "then deploy"}) {
			t.Fatalf("cancelled %v, destination queue %v", source.cancelled, got)
		}
		if a, _ := f.m.Active(t.Context(), switchRoot); strings.Contains(a.Pending, "Ocman stopped") {
			t.Fatalf("moved work described as stopped: %s", a.Pending)
		}
	}
}

// A pending question is dismissed. A stop that fails refuses the switch, with
// 503 when the platform is unreachable.
func TestSwitchStopFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"stopped", nil, http.StatusOK},
		{"refused", fmt.Errorf("turn is finalizing"), http.StatusConflict},
		{"unreachable", platforms.ErrPlatformUnreachable, http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSwitchFixture(t, platforms.Capabilities{Abort: true, BackgroundTaskStop: true})
			f.source.childBusy, f.source.tasks, f.source.native, f.source.permissions = false, nil, nil, nil
			f.source.questions = []platforms.LivePrompt{{"id": "q1", "questions": []any{map[string]any{"question": "Which database?"}}}}
			f.calls.abortErr = tc.err
			w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", "")
			var confirm platforms.SwitchConfirmation
			if err := json.Unmarshal(w.Body.Bytes(), &confirm); err != nil || len(confirm.Items) != 4 || confirm.Items[1].Description != "Which database?" {
				t.Fatalf("inventory %s: %v", w.Body.String(), err)
			}
			w = switchOn(f.m, t.Context(), "codex", switchRoot, "future", confirm.Token)
			if w.Code != tc.want || !slices.Contains(f.calls.calls, "question codex q1") {
				t.Fatalf("%d %s %v", w.Code, w.Body.String(), f.calls.calls)
			}
			if a, _ := f.m.Active(t.Context(), switchRoot); (a.Root != "") != (tc.err == nil) {
				t.Fatalf("switched = %v", a.Root != "")
			}
		})
	}
}

// remaining names whatever the previous execution still runs after the stops,
// and refuses when it cannot read the session.
func TestRemainingNamesUnstoppedWork(t *testing.T) {
	session := func(status db.SessionStatus, background int, tree ...db.Session) func(string) (*platforms.SessionDetail, error) {
		return func(id string) (*platforms.SessionDetail, error) {
			return &platforms.SessionDetail{Session: &db.Session{ID: id, Status: status, BackgroundTaskCount: background}, SessionTree: tree}, nil
		}
	}
	prompt := func(string) ([]platforms.LivePrompt, error) { return []platforms.LivePrompt{{}}, nil }
	for _, tc := range []struct {
		name, want string
		fake       *platformtest.Fake
		err        bool
	}{
		{name: "idle", fake: &platformtest.Fake{SessionFn: session(db.StatusDone, 0)}},
		{name: "turn", want: "the running turn", fake: &platformtest.Fake{SessionFn: session(db.StatusBusy, 0)}},
		{name: "subagent", want: "a subagent", fake: &platformtest.Fake{SessionFn: session(db.StatusDone, 0, db.Session{ID: "child", Status: db.StatusBusy})}},
		{name: "permission", want: "a permission prompt", fake: &platformtest.Fake{SessionFn: session(db.StatusDone, 0), ListPermissionsFn: prompt}},
		{name: "question", want: "a question", fake: &platformtest.Fake{SessionFn: session(db.StatusDone, 0), ListQuestionsFn: prompt}},
		{name: "unlisted background", want: "background work", fake: &platformtest.Fake{SessionFn: session(db.StatusDone, 1)}},
		{name: "missing", err: true, fake: &platformtest.Fake{SessionFn: func(string) (*platforms.SessionDetail, error) { return &platforms.SessionDetail{}, nil }}},
		{name: "unreadable", err: true, fake: &platformtest.Fake{SessionFn: func(string) (*platforms.SessionDetail, error) { return nil, fmt.Errorf("down") }}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := remaining(t.Context(), tc.fake, "ses_1")
			if (err != nil) != tc.err || got != tc.want {
				t.Fatalf("remaining = %q, %v", got, err)
			}
		})
	}
}

// A confirmation covers the turn the user agreed to stop. A newer turn, started
// before the confirmed request or while it stops earlier work, is never
// aborted under that consent: the user gets a fresh confirmation instead.
func TestSwitchConfirmationBindsToTurn(t *testing.T) {
	for _, during := range []bool{false, true} {
		t.Run(fmt.Sprintf("during stop %v", during), func(t *testing.T) {
			f := newSwitchFixture(t, platforms.Capabilities{Abort: true, BackgroundTaskStop: true})
			f.source.childBusy, f.source.tasks, f.source.native = false, nil, nil
			var confirm platforms.SwitchConfirmation
			if w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", ""); json.Unmarshal(w.Body.Bytes(), &confirm) != nil || confirm.Token == "" {
				t.Fatalf("inventory %d %s", w.Code, w.Body.String())
			}
			turnover := func() { f.source.texts = append(f.source.texts, "a newer request") }
			if during {
				f.calls.onPermission = turnover
			} else {
				turnover()
			}
			w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", confirm.Token)
			var fresh platforms.SwitchConfirmation
			if err := json.Unmarshal(w.Body.Bytes(), &fresh); w.Code != http.StatusConflict || err != nil || fresh.Code != platforms.SwitchConfirmCode || fresh.Token == "" || fresh.Token == confirm.Token {
				t.Fatalf("turnover not reconfirmed: %d %s", w.Code, w.Body.String())
			}
			for _, call := range f.calls.calls {
				if strings.HasPrefix(call, "abort") {
					t.Fatalf("newer turn stopped under the old confirmation: %v", f.calls.calls)
				}
			}
			if a, _ := f.m.Active(t.Context(), switchRoot); a.Root != "" {
				t.Fatalf("switched without consent: %+v", a)
			}
		})
	}
}

// A running turn Ocman cannot identify is not stopped on a guess.
func TestSwitchRefusesUnidentifiedTurn(t *testing.T) {
	f := newSwitchFixture(t, platforms.Capabilities{Abort: true, BackgroundTaskStop: true})
	f.source.texts = nil
	w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "identify") {
		t.Fatalf("unidentified turn: %d %s", w.Code, w.Body.String())
	}
}

// A follow-up the platform held is staged in Ocman's queue before it is
// cancelled there, so a handoff that fails afterwards keeps it, in order, on
// the source.
func TestSwitchKeepsCancelledFollowUpWhenHandoffFails(t *testing.T) {
	f := newSwitchFixture(t, platforms.Capabilities{Abort: true, BackgroundTaskStop: true})
	f.source.status, f.source.childBusy, f.source.tasks, f.source.native, f.source.permissions = db.StatusDone, false, nil, nil, nil
	source := &heldFake{workFake: f.source, held: []platforms.NativeQueuedMessage{{ID: "n1", Text: "held natively"}}}
	dest := &historyFake{Fake: &platformtest.Fake{Caps: platforms.Capabilities{Composer: true}}}
	f.m.Lookup = func(id platforms.ID) (platforms.Platform, bool) {
		if id == "codex" {
			return source, true
		}
		return dest, true
	}
	f.m.Create = func(http.ResponseWriter, *http.Request, string, platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
		return nil, platforms.ErrPlatformUnreachable
	}
	var confirm platforms.SwitchConfirmation
	if w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", ""); json.Unmarshal(w.Body.Bytes(), &confirm) != nil || confirm.Token == "" {
		t.Fatalf("inventory %s", w.Body.String())
	}
	if w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", confirm.Token); w.Code < 400 {
		t.Fatalf("failed handoff reported success: %d", w.Code)
	}
	if got := f.queued(t, "codex", switchRoot); !slices.Equal(source.cancelled, []string{"n1"}) || !slices.Equal(got, []string{"held natively", "then deploy"}) {
		t.Fatalf("cancelled %v, source queue %v", source.cancelled, got)
	}
	if a, _ := f.m.Active(t.Context(), switchRoot); a.Root != "" {
		t.Fatalf("failed handoff committed: %+v", a)
	}
}

// The provider can accept a cancellation and lose the reply. Never drop or
// automatically send a potentially duplicate copy after this failure.
func TestSwitchUncertainCancellation(t *testing.T) {
	f := newSwitchFixture(t, platforms.Capabilities{Abort: true, BackgroundTaskStop: true})
	f.source.status, f.source.childBusy, f.source.tasks, f.source.native, f.source.permissions = db.StatusDone, false, nil, nil, nil
	source := &stuckHeld{heldFake: &heldFake{workFake: f.source, held: []platforms.NativeQueuedMessage{{ID: "n1", Text: "held natively"}}}}
	f.m.Lookup = func(id platforms.ID) (platforms.Platform, bool) {
		if id == "codex" {
			return source, true
		}
		return &historyFake{Fake: &platformtest.Fake{Caps: platforms.Capabilities{Composer: true}}}, true
	}
	var confirm platforms.SwitchConfirmation
	_ = json.Unmarshal(switchOn(f.m, t.Context(), "codex", switchRoot, "future", "").Body.Bytes(), &confirm)
	if w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", confirm.Token); w.Code != http.StatusConflict {
		t.Fatalf("uncancellable follow-up: %d %s", w.Code, w.Body.String())
	}
	rows, err := f.store.ListQueuedMessages(t.Context(), "codex", switchRoot)
	if err != nil || len(rows) != 2 || !rows[0].Blocked || rows[0].Text != "held natively" || rows[1].Text != "then deploy" {
		t.Fatalf("source queue %+v: %v", rows, err)
	}
}

type stuckHeld struct{ *heldFake }

func (s stuckHeld) CancelNativeQueued(context.Context, platforms.CancelNativeQueuedRequest) error {
	s.held = nil
	return fmt.Errorf("lost acknowledgement")
}

// Selections a moved follow-up made for the previous platform are cleared, and
// the confirmation says so; selections the destination accepts are kept.
func TestSwitchClearsSourceSelections(t *testing.T) {
	f := newSwitchFixture(t, platforms.Capabilities{Abort: true, BackgroundTaskStop: true})
	f.source.status, f.source.childBusy, f.source.tasks, f.source.native, f.source.permissions = db.StatusDone, false, nil, nil, nil
	if err := f.store.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "q2", Platform: "codex", SessionID: switchRoot, Text: "and test", Model: "codex:openai/gpt-5", Reasoning: "high"}); err != nil {
		t.Fatal(err)
	}
	var confirm platforms.SwitchConfirmation
	_ = json.Unmarshal(switchOn(f.m, t.Context(), "codex", switchRoot, "future", "").Body.Bytes(), &confirm)
	if len(confirm.Items) < 2 || confirm.Items[0].Description != "then deploy" || confirm.Items[1].Description != "and test; model and reasoning overrides cleared" {
		t.Fatalf("items %+v", confirm.Items)
	}
	if w := switchOn(f.m, t.Context(), "codex", switchRoot, "future", confirm.Token); w.Code != http.StatusOK {
		t.Fatalf("switch: %d %s", w.Code, w.Body.String())
	}
	rows, _ := f.store.ListQueuedMessages(t.Context(), "future", switchDest)
	if len(rows) != 2 || rows[1].Model != "" || rows[1].Reasoning != "" {
		t.Fatalf("moved rows %+v", rows)
	}
}

// Selections are checked against the destination: one of the same kind keeps
// what it accepts, another kind keeps only models qualified for it.
func TestCarrySelections(t *testing.T) {
	p := platforms.Platform(&platformtest.Fake{})
	connection := kindFake{p, "codex"}
	for _, tc := range []struct {
		name, source, target string
		from, to             platforms.Platform
		in, want             state.QueuedMessage
		note                 string
	}{
		{"same kind keeps", "r-a:codex", "r-a:codex", p, p, state.QueuedMessage{Model: "gpt-5", Agent: "plan", Reasoning: "high"}, state.QueuedMessage{Model: "gpt-5", Agent: "plan", Reasoning: "high"}, ""},
		{"same kind, other connection", "cnx_a", "cnx_b", connection, connection, state.QueuedMessage{Model: "cnx_a:openai/gpt-5", Reasoning: "high"}, state.QueuedMessage{Reasoning: "high"}, "; model override cleared"},
		{"destination model kept", "codex", "claudecode", p, p, state.QueuedMessage{Model: "claudecode:anthropic/opus"}, state.QueuedMessage{Model: "claudecode:anthropic/opus"}, ""},
		{"unqualified source model", "opencode", "claudecode", p, p, state.QueuedMessage{Model: "anthropic/opus", Agent: "build"}, state.QueuedMessage{}, "; model and agent overrides cleared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in
			if note := clearedNote(carrySelections(tc.from, tc.to, tc.source, tc.target, &got)); got != tc.want || note != tc.note {
				t.Fatalf("got %+v %q, want %+v %q", got, note, tc.want, tc.note)
			}
		})
	}
}

type kindFake struct {
	platforms.Platform
	kind platforms.ID
}

func (f kindFake) NativeKind() platforms.ID { return f.kind }

func (m *mutator) StopNativeWork(ctx context.Context, platform, sessionID string, ids []string) error {
	m.record(fmt.Sprintf("native %s %s %s", platform, sessionID, strings.Join(ids, ",")))
	if m.work != nil {
		return m.work.StopNativeWork(ctx, sessionID, ids)
	}
	return nil
}
