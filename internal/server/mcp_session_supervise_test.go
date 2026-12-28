package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ocman/ocman/internal/convevents"
	"github.com/ocman/ocman/internal/db"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessionfailure"
	"github.com/ocman/ocman/internal/state"
)

// supervisedPlatform serves a lifecycle and prompts a test changes mid-wait.
type supervisedPlatform struct {
	*fakePlatform
	mu          sync.Mutex
	lifecycle   platforms.SessionLifecycle
	err         error
	refreshErr  error
	permissions []platforms.LivePrompt
	observed    []platforms.LivePrompt
	listErr     func() error
	reads       chan struct{}
}

func (p *supervisedPlatform) SessionLifecycle(_ context.Context, id string) (*platforms.SessionLifecycle, error) {
	select {
	case p.reads <- struct{}{}:
	default:
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if id != "target" {
		return nil, platforms.ErrNotFound
	}
	lifecycle := p.lifecycle
	return &lifecycle, p.err
}

func (p *supervisedPlatform) RefreshPermissions(context.Context, string) ([]platforms.LivePrompt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.permissions, p.refreshErr
}

func (p *supervisedPlatform) ListPermissions(context.Context, string) ([]platforms.LivePrompt, error) {
	if p.listErr != nil {
		return nil, p.listErr()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.observed, nil
}

func (p *supervisedPlatform) set(change func(*supervisedPlatform)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	change(p)
}

func superviseFixture(t *testing.T, platform string, status db.SessionStatus) (*Server, *supervisedPlatform) {
	t.Helper()
	confirm, unanswered, backstop, gap := waitConfirm, waitUnanswered, waitBackstop, waitMinReadGap
	t.Cleanup(func() {
		waitConfirm, waitUnanswered, waitBackstop, waitMinReadGap = confirm, unanswered, backstop, gap
	})
	// The backstop is out of reach, so only events can end a wait early.
	waitConfirm, waitUnanswered, waitBackstop, waitMinReadGap = 20*time.Millisecond, 300*time.Millisecond, time.Hour, time.Millisecond
	srv, reg := newSessionsTestServer(t)
	p := &supervisedPlatform{fakePlatform: &fakePlatform{PlatformID: platform}, reads: make(chan struct{}, 100)}
	p.lifecycle = platforms.SessionLifecycle{Status: status, LatestMessageRole: "assistant"}
	reg.Register(p)
	return srv, p
}

// waitOnFakeClock runs one wait whose timers do not depend on machine load.
func waitOnFakeClock(t *testing.T, srv *Server, platform string, timeout time.Duration) (got internalmcp.SessionWait, err error) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		got, err = (sessionMCPService{srv}).WaitSession(t.Context(), platform, "target", timeout)
	})
	return got, err
}

func TestMCPWaitSettledStates(t *testing.T) {
	for status, want := range map[db.SessionStatus]string{
		db.StatusWaiting: "idle", db.StatusDone: "idle", db.StatusError: "error", db.StatusInterrupted: "interrupted",
	} {
		srv, _ := superviseFixture(t, "opencode", status)
		got, err := (sessionMCPService{srv}).WaitSession(t.Context(), "opencode", "target", 10*time.Second)
		if err != nil || got.State != want || got.TimedOut || got.NeedsUser || got.SessionID != "target" || got.Platform != "opencode" {
			t.Fatalf("%s: %#v, %v", status, got, err)
		}
	}
}

// Both owners' lifecycle edges end a wait without the backstop.
func TestMCPWaitReturnsOnIdleEvent(t *testing.T) {
	for _, platform := range []string{"opencode", "r-machine:opencode"} {
		t.Run(platform, func(t *testing.T) {
			srv, p := superviseFixture(t, platform, db.StatusBusy)
			go func() {
				<-p.reads
				p.set(func(p *supervisedPlatform) { p.lifecycle.Status = db.StatusDone })
				srv.broadcastSessionPatch(platform, "other", nil)
				srv.broadcastSessionPatch(platform, "target", nil)
			}()
			got, err := (sessionMCPService{srv}).WaitSession(t.Context(), platform, "target", 10*time.Second)
			if err != nil || got.State != "idle" || got.TimedOut {
				t.Fatalf("wait = %#v, %v", got, err)
			}
			if srv.broadcastHub.hasSubscribers() {
				t.Fatal("wait left its subscription behind")
			}
		})
	}
}

func TestMCPWaitTimesOutWhileRunning(t *testing.T) {
	for _, status := range []db.SessionStatus{db.StatusBusy, db.StatusLimited} {
		srv, _ := superviseFixture(t, "opencode", status)
		got, err := waitOnFakeClock(t, srv, "opencode", 5*time.Second)
		if err != nil || !got.TimedOut || got.State != string(status) {
			t.Fatalf("%s: %#v, %v", status, got, err)
		}
	}
}

// A prompt accepted a moment ago still reads as the previous settled turn.
func TestMCPWaitIgnoresTurnThatHasNotStarted(t *testing.T) {
	srv, p := superviseFixture(t, "opencode", db.StatusDone)
	p.lifecycle.LatestMessageRole = "user"
	var got internalmcp.SessionWait
	var err error
	synctest.Test(t, func(t *testing.T) {
		go func() {
			time.Sleep(3 * waitConfirm)
			p.set(func(p *supervisedPlatform) { p.lifecycle.Status = db.StatusBusy })
			srv.broadcastSessionPatch("opencode", "target", nil)
		}()
		got, err = (sessionMCPService{srv}).WaitSession(t.Context(), "opencode", "target", 600*time.Millisecond)
	})
	if err != nil || !got.TimedOut || got.State != "busy" {
		t.Fatalf("wait = %#v, %v", got, err)
	}
}

func TestMCPWaitReportsPendingPrompts(t *testing.T) {
	srv, p := superviseFixture(t, "opencode", db.StatusBusy)
	long := strings.Repeat("é", maxPendingText+1)
	p.permissions = []platforms.LivePrompt{{"id": "per_1", "sessionID": "child", "permission": "bash", "patterns": []any{"rm -rf build", long}}}
	p.ListQuestionsFn = func(string) ([]platforms.LivePrompt, error) {
		return []platforms.LivePrompt{{"id": "que_1", "sessionID": "target", "questions": []any{
			map[string]any{"header": "DB", "question": "Which database?", "multiple": true, "options": []any{map[string]any{"label": "SQLite"}, map[string]any{"label": "Postgres"}}},
		}}}, nil
	}
	svc := sessionMCPService{srv}
	got, err := svc.WaitSession(t.Context(), "", "target", 10*time.Second)
	if err == nil {
		t.Fatalf("a fake without Session cannot be found without platform: %#v", got)
	}
	got, err = svc.WaitSession(t.Context(), "opencode", "target", 10*time.Second)
	if err != nil || !got.NeedsUser || got.TimedOut || got.State != "busy" || len(got.Pending) != 2 {
		t.Fatalf("wait = %#v, %v", got, err)
	}
	text, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `"pending":[{"kind":"permission","session_id":"child","permission":"bash","patterns":["rm -rf build","` + strings.Repeat("é", maxPendingText) + `…"]},` +
		`{"kind":"question","questions":[{"header":"DB","question":"Which database?","options":["SQLite","Postgres"],"multiple":true}]}]`
	if !strings.Contains(string(text), want) {
		t.Fatalf("pending = %s", text)
	}
	if prompts, err := svc.SessionPrompts(t.Context(), "opencode", "target"); err != nil || !prompts.NeedsUser || len(prompts.Pending) != 2 {
		t.Fatalf("get prompts = %#v, %v", prompts, err)
	}
	for i := range maxPendingPrompts {
		p.permissions = append(p.permissions, platforms.LivePrompt{"id": fmt.Sprint(i), "sessionID": "target", "permission": "bash"})
	}
	if prompts, err := svc.SessionPrompts(t.Context(), "opencode", "target"); err != nil || len(prompts.Pending) != maxPendingPrompts || !prompts.PendingTruncated {
		t.Fatalf("capped prompts = %#v, %v", prompts, err)
	}
}

func TestMCPPendingMarksShortenedLists(t *testing.T) {
	long := make([]any, maxPendingListed+1)
	options := make([]any, maxPendingListed+1)
	questions := make([]any, maxPendingListed+1)
	for i := range long {
		long[i] = fmt.Sprint("p", i)
		options[i] = map[string]any{"label": fmt.Sprint("o", i)}
		questions[i] = map[string]any{"question": fmt.Sprint("q", i), "options": []any{}}
	}
	for name, prompt := range map[string]platforms.LivePrompt{
		"patterns":  {"id": "1", "sessionID": "target", "permission": "bash", "patterns": long},
		"options":   {"id": "1", "sessionID": "target", "questions": []any{map[string]any{"question": "Which?", "options": options}}},
		"questions": {"id": "1", "sessionID": "target", "questions": questions},
	} {
		srv, p := superviseFixture(t, "opencode", db.StatusBusy)
		if name == "patterns" {
			p.permissions = []platforms.LivePrompt{prompt}
		} else {
			p.ListQuestionsFn = func(string) ([]platforms.LivePrompt, error) { return []platforms.LivePrompt{prompt}, nil }
		}
		if got, err := (sessionMCPService{srv}).SessionPrompts(t.Context(), "opencode", "target"); err != nil || len(got.Pending) != 1 || !got.PendingTruncated {
			t.Errorf("%s: %#v, %v", name, got, err)
		}
	}
}

// The remote owner's judge decision only travels with its observed list.
func TestMCPWaitLeavesAutoReviewedPermissionToTheJudge(t *testing.T) {
	const platform = "r-machine:opencode"
	srv, p := superviseFixture(t, platform, db.StatusBusy)
	p.permissions = []platforms.LivePrompt{{"id": "per_1", "sessionID": "target", "permission": "bash"}}
	p.observed = []platforms.LivePrompt{{"id": "per_1", "sessionID": "target", platforms.NotificationDeferredField: true}}
	svc := sessionMCPService{srv}
	got, err := waitOnFakeClock(t, srv, platform, 5*time.Second)
	if err != nil || !got.TimedOut || got.NeedsUser || len(got.Pending) != 1 || !got.Pending[0].AutoReview {
		t.Fatalf("judged permission = %#v, %v", got, err)
	}
	p.observed[0] = platforms.LivePrompt{"id": "per_1", "sessionID": "target", platforms.NotificationDeferredField: false}
	got, err = svc.WaitSession(t.Context(), platform, "target", 10*time.Second)
	if err != nil || got.TimedOut || !got.NeedsUser || got.Pending[0].AutoReview {
		t.Fatalf("flagged permission = %#v, %v", got, err)
	}
}

func TestMCPWaitUnreadablePrompts(t *testing.T) {
	srv, p := superviseFixture(t, "opencode", db.StatusBusy)
	svc := sessionMCPService{srv}
	p.refreshErr = platforms.ErrPlatformUnreachable
	got, err := waitOnFakeClock(t, srv, "opencode", 5*time.Second)
	if err != nil || !got.TimedOut || !got.PendingUnknown {
		t.Fatalf("running = %#v, %v", got, err)
	}
	// Nothing waits in a settled session whose process is gone.
	p.lifecycle.Status, p.refreshErr = db.StatusDone, platforms.ErrNotRunning
	got, err = svc.WaitSession(t.Context(), "opencode", "target", 10*time.Second)
	if err != nil || got.State != "idle" || got.PendingUnknown || got.TimedOut {
		t.Fatalf("settled = %#v, %v", got, err)
	}
	// A platform without the authoritative read serves observed prompts.
	p.lifecycle.Status, p.refreshErr = db.StatusBusy, platforms.ErrUnsupported
	p.observed = []platforms.LivePrompt{{"id": "per_1", "sessionID": "target", "permission": "edit"}}
	got, err = svc.WaitSession(t.Context(), "opencode", "target", 10*time.Second)
	if err != nil || !got.NeedsUser || got.PendingUnknown {
		t.Fatalf("observed = %#v, %v", got, err)
	}
}

func TestMCPWaitFailsClosedAndHonorsCancellation(t *testing.T) {
	srv, p := superviseFixture(t, "r-machine:opencode", db.StatusBusy)
	svc := sessionMCPService{srv}
	if _, err := svc.WaitSession(t.Context(), "r-gone:opencode", "target", time.Second); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("disconnected owner = %v", err)
	}
	if _, err := svc.WaitSession(t.Context(), "unknown", "target", time.Second); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("unknown platform = %v", err)
	}
	if _, err := svc.WaitSession(t.Context(), "r-machine:opencode", "missing", time.Second); !errors.Is(err, platforms.ErrNotFound) {
		t.Fatalf("missing session = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	for len(p.reads) > 0 {
		<-p.reads
	}
	go func() { <-p.reads; cancel() }()
	if _, err := svc.WaitSession(ctx, "r-machine:opencode", "target", time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait = %v", err)
	}
	// Losing the machine mid-wait is an error, never a settled session.
	p.set(func(p *supervisedPlatform) { p.err = platforms.ErrRemoteOffline })
	if _, err := svc.WaitSession(t.Context(), "r-machine:opencode", "target", time.Minute); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("offline owner = %v", err)
	}
}

func TestMCPWaitWithoutSubscriptionUsesBackstop(t *testing.T) {
	srv, p := superviseFixture(t, "opencode", db.StatusBusy)
	waitBackstop = 10 * time.Millisecond
	for range maxWaitSubscribers {
		_, unsub := srv.subscribeWait()
		defer unsub()
	}
	go func() {
		<-p.reads
		if srv.broadcastHub.subscriberCount() != maxWaitSubscribers {
			t.Error("wait past the cap subscribed")
		}
		p.set(func(p *supervisedPlatform) { p.lifecycle.Status = db.StatusError })
	}()
	got, err := (sessionMCPService{srv}).WaitSession(t.Context(), "opencode", "target", 10*time.Second)
	if err != nil || got.State != "error" {
		t.Fatalf("wait = %#v, %v", got, err)
	}
}

func TestMCPSnapshotFallsBackToSessionRow(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	reg.Register(&fakePlatform{PlatformID: "opencode", SessionFn: func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Status: db.StatusBusy}}, nil
	}})
	svc := sessionMCPService{srv}
	target, err := svc.superviseTarget(t.Context(), "", "target")
	if err != nil || target.platform != "opencode" {
		t.Fatalf("target = %#v, %v", target, err)
	}
	if snapshot, err := svc.sessionSnapshot(t.Context(), target); err != nil || snapshot.state() != "busy" {
		t.Fatalf("snapshot = %#v, %v", snapshot, err)
	}
}

func TestMCPStopSessionOnlyByVerifiedCreator(t *testing.T) {
	s, caller, _, _ := provenanceFixture(t)
	var aborted []string
	for _, platform := range []string{"claudecode", "r-machine:claudecode"} {
		s.registry.Register(&fakePlatform{PlatformID: platform, AbortFn: func(req platforms.AbortRequest) error {
			aborted = append(aborted, platform+"/"+req.SessionID)
			return nil
		}})
	}
	for _, link := range []state.SessionCreator{
		{Platform: "claudecode", SessionID: "child", CreatorPlatform: "cnx_caller", CreatorSessionID: caller},
		{Platform: "r-machine:claudecode", SessionID: "child", CreatorPlatform: "cnx_caller", CreatorSessionID: caller},
		{Platform: "claudecode", SessionID: "sibling", CreatorPlatform: "cnx_caller", CreatorSessionID: "ocm_other"},
		{Platform: "claudecode", SessionID: "foreign", CreatorPlatform: "r-machine:opencode", CreatorSessionID: caller},
	} {
		if err := s.stateDB.RecordSessionCreator(t.Context(), link); err != nil {
			t.Fatal(err)
		}
	}
	svc := sessionMCPService{s}
	verified := &internalmcp.SessionCaller{Kind: "opencode", SessionID: "native-caller"}
	for _, test := range []struct {
		name, platform, id string
		caller             *internalmcp.SessionCaller
		want               error
	}{
		{"no caller", "claudecode", "child", nil, internalmcp.ErrStopUnverifiedCaller},
		{"unknown caller", "claudecode", "child", &internalmcp.SessionCaller{Kind: "opencode", SessionID: "forged"}, internalmcp.ErrStopUnverifiedCaller},
		{"caller of another platform", "claudecode", "child", &internalmcp.SessionCaller{Kind: "claudecode", SessionID: "native-caller"}, internalmcp.ErrStopUnverifiedCaller},
		{"another creator", "claudecode", "sibling", verified, internalmcp.ErrStopNotCreator},
		{"creator on another machine", "claudecode", "foreign", verified, internalmcp.ErrStopNotCreator},
		{"no creator", "claudecode", "unlinked", verified, internalmcp.ErrStopNotCreator},
		{"disconnected owner", "r-gone:claudecode", "child", verified, platforms.ErrRemoteOffline},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := svc.StopSession(t.Context(), test.platform, test.id, test.caller); !errors.Is(err, test.want) || len(aborted) != 0 {
				t.Fatalf("stop = %v, aborted = %v", err, aborted)
			}
		})
	}
	for _, platform := range []string{"claudecode", "r-machine:claudecode"} {
		aborted = nil
		got, err := svc.StopSession(t.Context(), platform, "child", verified)
		if err != nil || got != (internalmcp.StoppedSession{Platform: platform, SessionID: "child", Stopped: true}) || len(aborted) != 1 || aborted[0] != platform+"/child" {
			t.Fatalf("stop = %#v, %v, aborted = %v", got, err, aborted)
		}
	}
}

// Session arguments must not stand in for the transport's caller identity.
func TestMCPStopSessionThroughTransport(t *testing.T) {
	s, caller, _, _ := provenanceFixture(t)
	aborts := 0
	s.registry.Register(&fakePlatform{PlatformID: "claudecode", AbortFn: func(platforms.AbortRequest) error { aborts++; return nil }})
	if err := s.stateDB.RecordSessionCreator(t.Context(), state.SessionCreator{Platform: "claudecode", SessionID: "child", CreatorPlatform: "cnx_caller", CreatorSessionID: caller}); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"action": "stop", "platform": "claudecode", "session_id": "child"}
	refused := callProvenanceCreate(t, s, nil, args)
	if !strings.Contains(refused.Body.String(), "verified calling session") || aborts != 0 {
		t.Fatalf("unidentified stop = %s, aborts = %d", refused.Body, aborts)
	}
	stopped := callProvenanceCreate(t, s, map[string]any{"ai.opencode/sessionID": "native-caller"}, args)
	if !strings.Contains(stopped.Body.String(), "stopped") || aborts != 1 {
		t.Fatalf("creator stop = %s, aborts = %d", stopped.Body, aborts)
	}
}

// After platform switches the creator link still names the original connection
// and public ID, while reads and the abort use the active execution.
func TestMCPSuperviseSwitchedConversation(t *testing.T) {
	s, execution, _, _ := provenanceFixture(t)
	const root = "ocm_00000000-0000-4000-8000-000000000001"
	const callerRoot = "ocm_00000000-0000-4000-8000-000000000003"
	const callerNow = "ocm_00000000-0000-4000-8000-000000000004"
	for _, segment := range [][2]string{{root, execution}, {callerRoot, callerNow}} {
		if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,?,'cnx_caller',0,NULL)`, segment[0], segment[0], segment[0], segment[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.stateDB.RecordSessionCreator(t.Context(), state.SessionCreator{Platform: "old", SessionID: root, CreatorPlatform: "old", CreatorSessionID: callerRoot}); err != nil {
		t.Fatal(err)
	}
	svc := sessionMCPService{s}
	target, err := svc.superviseTarget(t.Context(), "", root)
	if err != nil || target.platform != "cnx_caller" || target.id != execution || target.public != root {
		t.Fatalf("target = %#v, %v", target, err)
	}
	for caller, want := range map[string]bool{callerNow: true, callerRoot: true, "ocm_other": false} {
		if got, err := svc.createdBy(t.Context(), target, caller); err != nil || got != want {
			t.Fatalf("created by %s = %v, %v", caller, got, err)
		}
	}
	verified := &internalmcp.SessionCaller{Kind: "opencode", SessionID: "native-caller"}
	unlock, _ := s.handoffModule().Lock(root)
	if _, err := svc.StopSession(t.Context(), "", root, verified); !errors.Is(err, internalmcp.ErrSessionChanging) {
		t.Fatalf("stop during a switch = %v", err)
	}
	unlock()
	if _, err := svc.StopSession(t.Context(), "", root, verified); !errors.Is(err, internalmcp.ErrStopNotCreator) {
		t.Fatalf("stop by another session = %v", err)
	}

	// The creator, itself switched since, stops the active execution.
	const child = "ocm_00000000-0000-4000-8000-000000000005"
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,'child-now','claudecode',0,NULL)`, child, child, child); err != nil {
		t.Fatal(err)
	}
	if err := s.stateDB.RecordSessionCreator(t.Context(), state.SessionCreator{Platform: "old", SessionID: child, CreatorPlatform: "old", CreatorSessionID: root}); err != nil {
		t.Fatal(err)
	}
	var aborted []string
	s.registry.Register(&fakePlatform{PlatformID: "claudecode", AbortFn: func(req platforms.AbortRequest) error {
		aborted = append(aborted, req.SessionID)
		return nil
	}})
	got, err := svc.StopSession(t.Context(), "", child, verified)
	if err != nil || got != (internalmcp.StoppedSession{Platform: "claudecode", SessionID: child, Stopped: true}) || len(aborted) != 1 || aborted[0] != "child-now" {
		t.Fatalf("stop = %#v, %v, aborted = %v", got, err, aborted)
	}
}

// A turn that fails before any reply leaves the prompt as the newest message
// and a finished status; only the recorded failure tells it from success.
func TestMCPWaitReportsTurnFailedWithoutReply(t *testing.T) {
	for _, platform := range []string{"opencode", "r-machine:opencode"} {
		for _, test := range []struct {
			name     string
			occurred int64
			want     string
		}{{"this turn", 200, "error"}, {"an earlier turn", 50, "idle"}} {
			t.Run(platform+" "+test.name, func(t *testing.T) {
				srv, p := superviseFixture(t, platform, db.StatusDone)
				p.lifecycle.LatestMessageRole, p.lifecycle.LatestMessageCreated = "user", 100
				failure := sessionfailure.Failure{SessionID: "target", EventID: "evt", Message: "bad model", OccurredAt: test.occurred}
				if isRemotePlatformID(platform) {
					// The owner adds its failures to the detail it serves.
					p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
						message, part := convevents.TurnFailureEntries(failure)
						return &platforms.SessionDetail{Session: &db.Session{ID: id}, Messages: []db.Message{message}, Parts: []db.Part{part}}, nil
					}
				} else if _, err := srv.stateDB.RecordTurnFailure(t.Context(), platform, failure); err != nil {
					t.Fatal(err)
				}
				got, err := (sessionMCPService{srv}).WaitSession(t.Context(), platform, "target", 10*time.Second)
				if err != nil || got.State != test.want || got.TimedOut {
					t.Fatalf("wait = %#v, %v", got, err)
				}
			})
		}
	}
}

// An agent that keeps calling with the shortest timeout must still learn that
// a session whose newest message is the user's has settled.
func TestMCPWaitShortestTimeoutSettlesUnansweredSession(t *testing.T) {
	confirm, unanswered, backstop := waitConfirm, waitUnanswered, waitBackstop
	srv, p := superviseFixture(t, "opencode", db.StatusInterrupted)
	waitConfirm, waitUnanswered, waitBackstop = confirm, unanswered, backstop
	p.lifecycle.LatestMessageRole = "user"
	got, err := waitOnFakeClock(t, srv, "opencode", 5*time.Second)
	if err != nil || got.TimedOut || got.State != "interrupted" {
		t.Fatalf("wait = %#v, %v", got, err)
	}
}

// Without a known newest message the prompt may be unanswered.
func TestMCPWaitTreatsUnknownNewestMessageAsUnanswered(t *testing.T) {
	srv, p := superviseFixture(t, "opencode", db.StatusDone)
	p.lifecycle.LatestMessageRole = ""
	got, err := waitOnFakeClock(t, srv, "opencode", waitUnanswered/2)
	if err != nil || !got.TimedOut {
		t.Fatalf("wait = %#v, %v", got, err)
	}
}

// A machine lost during any read after the lifecycle fails the wait, whatever
// the other reads returned. A stopped runtime on a connected machine does not.
func TestMCPWaitRemoteLostMidSnapshot(t *testing.T) {
	const platform = "r-machine:opencode"
	lose := func(p *supervisedPlatform) error {
		p.set(func(p *supervisedPlatform) { p.err = platforms.ErrRemoteOffline })
		return platforms.ErrRemoteOffline
	}
	permission := []platforms.LivePrompt{{"id": "per_1", "sessionID": "target", "permission": "bash"}}
	for _, test := range []struct {
		name   string
		status db.SessionStatus
		setup  func(*supervisedPlatform)
		want   error
	}{
		{"stopped runtime", db.StatusDone, func(p *supervisedPlatform) { p.refreshErr = platforms.ErrPlatformUnreachable }, nil},
		{"unreadable history", db.StatusDone, func(p *supervisedPlatform) {
			p.lifecycle.LatestMessageRole, p.lifecycle.LatestMessageCreated = "user", 100
			p.SessionFn = func(string) (*platforms.SessionDetail, error) { return nil, platforms.ErrHistorySyncing }
		}, nil},
		{"questions of a settled session", db.StatusDone, func(p *supervisedPlatform) {
			p.ListQuestionsFn = func(string) ([]platforms.LivePrompt, error) { return nil, lose(p) }
		}, platforms.ErrRemoteOffline},
		{"questions beside a known permission", db.StatusBusy, func(p *supervisedPlatform) {
			p.permissions, p.observed = permission, permission
			p.ListQuestionsFn = func(string) ([]platforms.LivePrompt, error) { return nil, lose(p) }
		}, platforms.ErrRemoteOffline},
		{"judge decision of a known permission", db.StatusBusy, func(p *supervisedPlatform) {
			p.permissions = permission
			p.listErr = func() error { return lose(p) }
		}, platforms.ErrRemoteOffline},
		{"turn failure history", db.StatusDone, func(p *supervisedPlatform) {
			p.lifecycle.LatestMessageRole, p.lifecycle.LatestMessageCreated = "user", 100
			p.SessionFn = func(string) (*platforms.SessionDetail, error) { return nil, lose(p) }
		}, platforms.ErrRemoteOffline},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, p := superviseFixture(t, platform, test.status)
			// Return after the first snapshot, so no later read can catch the loss.
			waitConfirm, waitUnanswered = 0, 0
			test.setup(p)
			got, err := (sessionMCPService{srv}).WaitSession(t.Context(), platform, "target", 10*time.Second)
			if !errors.Is(err, test.want) || test.want == nil && (got.State != "idle" || got.TimedOut || got.NeedsUser) {
				t.Fatalf("wait = %#v, %v", got, err)
			}
		})
	}
}

func TestMCPWaitEndsOnShutdown(t *testing.T) {
	srv, p := superviseFixture(t, "opencode", db.StatusBusy)
	ctx, stop := context.WithCancel(t.Context())
	srv.lifetimeCtx = ctx
	go func() { <-p.reads; stop() }()
	if got, err := (sessionMCPService{srv}).WaitSession(t.Context(), "opencode", "target", time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait = %#v, %v", got, err)
	}
}

// Agents waiting must never cost a browser its event stream.
func TestMCPWaitsLeaveBrowserSlotsFree(t *testing.T) {
	srv, _ := superviseFixture(t, "opencode", db.StatusBusy)
	for range maxWaitSubscribers + 1 {
		_, unsub := srv.subscribeWait()
		defer unsub()
	}
	if got := srv.broadcastHub.subscriberCount(); got != maxWaitSubscribers {
		t.Fatalf("waits subscribed = %d", got)
	}
	for i := range maxBroadcastSubscribers {
		_, unsub, err := srv.broadcastHub.subscribeLimited()
		if err != nil {
			t.Fatalf("browser %d rejected: %v", i, err)
		}
		defer unsub()
	}
	if _, _, err := srv.broadcastHub.subscribeLimited(); err == nil {
		t.Fatal("browser past the cap accepted")
	}
}
