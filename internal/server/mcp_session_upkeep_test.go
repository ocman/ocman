package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	internalmcp "github.com/ocman/ocman/internal/mcp"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var verifiedCaller = &internalmcp.SessionCaller{Kind: "opencode", SessionID: "native-caller"}

func upkeepMessage(data string) db.Message { return db.Message{Data: json.RawMessage(data)} }

// upkeepPlatform registers a platform whose session "child" the verified
// caller created.
func upkeepPlatform(t *testing.T, s *Server, caller, platform string) *fakePlatform {
	t.Helper()
	p := &fakePlatform{PlatformID: platform, Caps: platforms.Capabilities{Compact: true, Fork: true}}
	p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		if id == "missing" {
			return nil, platforms.ErrNotFound
		}
		return &platforms.SessionDetail{Session: &db.Session{ID: id, Status: db.StatusDone, TimeUpdated: 1000}, Messages: []db.Message{
			upkeepMessage(`{"providerID":"p","modelID":"old"}`), upkeepMessage(`{"providerID":"p","modelID":"team/new"}`), upkeepMessage(`{"role":"user"}`),
		}}, nil
	}
	s.registry.Register(p)
	if err := s.stateDB.RecordSessionCreator(t.Context(), state.SessionCreator{Platform: platform, SessionID: "child", CreatorPlatform: "cnx_caller", CreatorSessionID: caller}); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMCPCompactSession(t *testing.T) {
	s, caller, _, _ := provenanceFixture(t)
	svc := sessionMCPService{s}
	for _, platform := range []string{"claudecode", "r-machine:claudecode"} {
		var compacted []platforms.CompactRequest
		p := upkeepPlatform(t, s, caller, platform)
		p.CompactFn = func(req platforms.CompactRequest) error { compacted = append(compacted, req); return nil }
		got, err := svc.CompactSession(t.Context(), platform, "child", verifiedCaller)
		if err != nil || got != (internalmcp.CompactingSession{Platform: platform, SessionID: "child", Compacting: true}) {
			t.Fatalf("compact = %#v, %v", got, err)
		}
		if len(compacted) != 1 || compacted[0] != (platforms.CompactRequest{SessionID: "child", ProviderID: "p", ModelID: "team/new"}) {
			t.Fatalf("requests = %#v", compacted)
		}
	}
}

func TestMCPCompactSessionRefusals(t *testing.T) {
	s, caller, _, _ := provenanceFixture(t)
	svc := sessionMCPService{s}
	p := upkeepPlatform(t, s, caller, "claudecode")
	compacts := 0
	p.CompactFn = func(platforms.CompactRequest) error { compacts++; return nil }
	refuse := func(platform, id string, caller *internalmcp.SessionCaller, want error) {
		t.Helper()
		if _, err := svc.CompactSession(t.Context(), platform, id, caller); !errors.Is(err, want) || compacts != 0 {
			t.Fatalf("compact %s = %v, want %v, compacts = %d", id, err, want, compacts)
		}
	}
	refuse("claudecode", "child", nil, internalmcp.ErrCompactUnverifiedCaller)
	refuse("claudecode", "child", &internalmcp.SessionCaller{Kind: "opencode", SessionID: "forged"}, internalmcp.ErrCompactUnverifiedCaller)
	refuse("claudecode", "unlinked", verifiedCaller, internalmcp.ErrCompactNotCreator)
	refuse("", caller, verifiedCaller, internalmcp.ErrCompactSelf)
	refuse("r-gone:claudecode", "child", verifiedCaller, platforms.ErrRemoteOffline)

	session := p.SessionFn
	detail := func(change func(*platforms.SessionDetail)) {
		p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
			d, err := session(id)
			change(d)
			return d, err
		}
	}
	for _, status := range []db.SessionStatus{db.StatusBusy, db.StatusLimited} {
		detail(func(d *platforms.SessionDetail) { d.Session.Status = status })
		refuse("claudecode", "child", verifiedCaller, internalmcp.ErrCompactBusy)
	}
	detail(func(d *platforms.SessionDetail) { d.Messages, d.DefaultModel = nil, "p/default" })
	refuse("claudecode", "child", verifiedCaller, internalmcp.ErrCompactNoModel)
	detail(func(d *platforms.SessionDetail) { d.Messages = d.Messages[2:] })
	refuse("claudecode", "child", verifiedCaller, internalmcp.ErrCompactNoModel)
	p.Caps.Compact = false
	refuse("claudecode", "child", verifiedCaller, internalmcp.ErrCompactUnsupported)

	// An unknown reply model falls back to the session's default.
	p.Caps.Compact = true
	detail(func(d *platforms.SessionDetail) { d.Messages, d.DefaultModel = d.Messages[2:], "p/default" })
	p.CompactFn = func(req platforms.CompactRequest) error {
		if req.ProviderID != "p" || req.ModelID != "default" {
			t.Errorf("request = %#v", req)
		}
		return platforms.ErrBusy
	}
	refuse("claudecode", "child", verifiedCaller, platforms.ErrBusy)
}

// A platform that answers only after summarizing must not hold up the caller or
// keep the conversation locked, which would refuse Stop and new messages.
func TestMCPCompactSessionReturnsWhileThePlatformWorks(t *testing.T) {
	s, caller, _, _ := provenanceFixture(t)
	s.compactGrace = time.Millisecond
	const child = "ocm_00000000-0000-4000-8000-000000000005"
	p := upkeepPlatform(t, s, caller, "claudecode")
	if _, err := s.stateDB.SQL().Exec(`INSERT INTO session_segment(root,seq,binding,platform,start_count,end_count) VALUES(?,0,?,'old',0,1),(?,1,'child-now','claudecode',0,NULL)`, child, child, child); err != nil {
		t.Fatal(err)
	}
	if err := s.stateDB.RecordSessionCreator(t.Context(), state.SessionCreator{Platform: "old", SessionID: child, CreatorPlatform: "cnx_caller", CreatorSessionID: caller}); err != nil {
		t.Fatal(err)
	}
	finish := make(chan string, 1)
	block := make(chan struct{})
	p.CompactFn = func(req platforms.CompactRequest) error { <-block; finish <- req.SessionID; return nil }
	svc := sessionMCPService{s}
	got, err := svc.CompactSession(t.Context(), "", child, verifiedCaller)
	if err != nil || !got.Compacting || got.SessionID != child || got.Platform != "claudecode" {
		t.Fatalf("compact = %#v, %v", got, err)
	}
	aborted := ""
	p.AbortFn = func(req platforms.AbortRequest) error { aborted = req.SessionID; return nil }
	if _, err := svc.StopSession(t.Context(), "", child, verifiedCaller); err != nil || aborted != "child-now" {
		t.Fatalf("stop during compaction = %v, aborted %q", err, aborted)
	}
	close(block)
	if id := <-finish; id != "child-now" {
		t.Fatalf("compacted %q", id)
	}
	s.sessionLifecycleModule().Finalize()
}

func TestMCPForkSession(t *testing.T) {
	s, caller, _, _ := provenanceFixture(t)
	svc := sessionMCPService{s}
	for _, platform := range []string{"claudecode", "r-machine:claudecode"} {
		p := upkeepPlatform(t, s, caller, platform)
		p.SendMessageFn = func(platforms.SendMessageRequest) error { t.Error("forking started a turn"); return nil }
		var requests []platforms.ForkSessionRequest
		p.ForkSessionFn = func(req platforms.ForkSessionRequest) (*platforms.CreateSessionResponse, error) {
			requests = append(requests, req)
			return &platforms.CreateSessionResponse{ID: "fork" + req.MessageID}, nil
		}
		// Anyone may fork, whoever created the source.
		got, err := svc.ForkSession(t.Context(), platform, "unlinked", "", verifiedCaller)
		if err != nil || got != (internalmcp.ForkedSession{Platform: platform, SessionID: "fork"}) || len(requests) != 1 || requests[0].SessionID != "unlinked" {
			t.Fatalf("fork = %#v, %v, requests = %#v", got, err, requests)
		}
		creator, err := s.stateDB.GetSessionCreator(t.Context(), platform, "fork")
		if err != nil || creator == nil || creator.CreatorSessionID != caller || creator.CreatorPlatform != "cnx_caller" {
			t.Fatalf("creator = %#v, %v", creator, err)
		}
		if _, err := svc.ForkSession(t.Context(), platform, "unlinked", "msg", nil); !errors.Is(err, internalmcp.ErrForkMessageUnsupported) || len(requests) != 1 {
			t.Fatalf("fork at message = %v", err)
		}
		p.Caps.ForkAtMessage = true
		if got, err := svc.ForkSession(t.Context(), platform, "unlinked", "msg", nil); err != nil || got.SessionID != "forkmsg" || requests[1].MessageID != "msg" {
			t.Fatalf("fork at message = %#v, %v", got, err)
		}
		if creator, err := s.stateDB.GetSessionCreator(t.Context(), platform, "forkmsg"); err != nil || creator != nil {
			t.Fatalf("creator without caller = %#v, %v", creator, err)
		}
	}
}

func TestMCPForkSessionRefusals(t *testing.T) {
	s, caller, _, _ := provenanceFixture(t)
	svc := sessionMCPService{s}
	p := upkeepPlatform(t, s, caller, "claudecode")
	p.Caps.ForkAtMessage = true
	p.ForkSessionFn = func(platforms.ForkSessionRequest) (*platforms.CreateSessionResponse, error) {
		t.Error("forked")
		return nil, platforms.ErrUnsupported
	}
	forged := &internalmcp.SessionCaller{Kind: "opencode", SessionID: "forged"}
	for _, test := range []struct {
		platform, id, message string
		caller                *internalmcp.SessionCaller
		want                  error
	}{
		{"claudecode", "child", "", forged, internalmcp.ErrForkUnverifiedCaller},
		{"claudecode", "missing", "", nil, platforms.ErrNotFound},
		{"r-gone:claudecode", "child", "", nil, platforms.ErrRemoteOffline},
		{"claudecode", "child", "segment0_msg", nil, internalmcp.ErrInvalidSessionCreate},
	} {
		if _, err := svc.ForkSession(t.Context(), test.platform, test.id, test.message, test.caller); !errors.Is(err, test.want) {
			t.Fatalf("%+v: fork = %v", test, err)
		}
	}
	p.Caps.Fork = false
	if _, err := svc.ForkSession(t.Context(), "claudecode", "child", "", nil); !errors.Is(err, internalmcp.ErrForkUnsupported) {
		t.Fatalf("fork = %v", err)
	}
	p.Caps.Fork = true
	p.ForkSessionFn = func(platforms.ForkSessionRequest) (*platforms.CreateSessionResponse, error) {
		return nil, platforms.ErrBusy
	}
	if _, err := svc.ForkSession(t.Context(), "claudecode", "child", "", nil); !errors.Is(err, platforms.ErrBusy) {
		t.Fatalf("fork = %v", err)
	}
}

// Only a guarantee that nothing was created makes a failed fork definite. A
// remote that timed out or disconnected may have forked already.
func TestMCPForkSessionUncertainOutcome(t *testing.T) {
	s, caller, _, _ := provenanceFixture(t)
	p := upkeepPlatform(t, s, caller, "r-machine:claudecode")
	hook := logtest.NewGlobal()
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(make(log.LevelHooks)) })
	for _, test := range []struct {
		err               error
		uncertain, logged bool
	}{
		{status.Error(codes.DeadlineExceeded, "deadline"), true, true},
		{errors.Join(platforms.ErrPlatformUnreachable, status.Error(codes.Unavailable, "transport is closing")), true, true},
		{&platforms.CreationPendingError{SessionID: "maybe", Err: platforms.ErrBusy}, true, true},
		// Rejected before creation is not always a refusal: the platform may be broken.
		{errors.Join(platforms.ErrCreationRejected, errors.New("installation is unavailable")), false, true},
		{errors.Join(platforms.ErrCreationRejected, platforms.ErrPlatformUnreachable), false, false},
		{errors.Join(platforms.ErrCreationRejected, platforms.ErrBusy), false, false},
		{platforms.ErrNotRunning, false, false},
		{platforms.ErrRemoteOffline, false, false},
		{platforms.ErrNotFound, false, false},
		{platforms.ErrUnsupported, false, false},
		{platforms.ErrBusy, false, false},
	} {
		hook.Reset()
		p.ForkSessionFn = func(platforms.ForkSessionRequest) (*platforms.CreateSessionResponse, error) { return nil, test.err }
		_, err := sessionMCPService{s}.ForkSession(t.Context(), "r-machine:claudecode", "child", "", nil)
		if !errors.Is(err, test.err) || errors.Is(err, internalmcp.ErrForkUncertain) != test.uncertain {
			t.Errorf("%v: fork = %v", test.err, err)
		}
		// The agent never sees the cause of an uncertain or failed fork, so the
		// log keeps it. Refusals are ordinary answers.
		if logged := len(hook.AllEntries()) > 0; logged != test.logged {
			t.Errorf("%v: logged = %v", test.err, logged)
		}
	}
	// A failed read before the fork proves nothing was created.
	p.SessionFn = func(string) (*platforms.SessionDetail, error) { return nil, platforms.ErrPlatformUnreachable }
	if _, err := (sessionMCPService{s}).ForkSession(t.Context(), "r-machine:claudecode", "child", "", nil); !errors.Is(err, platforms.ErrPlatformUnreachable) || errors.Is(err, internalmcp.ErrForkUncertain) {
		t.Errorf("unreachable before the fork = %v", err)
	}
}

// Nobody receives the answer after a dropped connection, so the log is the only
// trace of a fork that may exist.
func TestMCPForkSessionLogsFailureAfterDisconnect(t *testing.T) {
	s, caller, _, _ := provenanceFixture(t)
	p := upkeepPlatform(t, s, caller, "r-machine:claudecode")
	hook := logtest.NewGlobal()
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(make(log.LevelHooks)) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.ForkSessionFn = func(platforms.ForkSessionRequest) (*platforms.CreateSessionResponse, error) {
		cancel()
		return nil, platforms.ErrPlatformUnreachable
	}
	if _, err := (sessionMCPService{s}).ForkSession(ctx, "r-machine:claudecode", "child", "", nil); !errors.Is(err, internalmcp.ErrForkUncertain) {
		t.Fatalf("fork = %v", err)
	}
	for _, entry := range hook.AllEntries() {
		if entry.Message == "MCP forking session failed" {
			return
		}
	}
	t.Fatal("the failed fork was not logged")
}

func snoozedUntil(t *testing.T, srv *Server, platform string) int64 {
	t.Helper()
	snoozed, err := srv.stateDB.SnoozedSessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return snoozed[state.Key{Platform: platform, SessionID: "target"}]
}

func TestMCPSnoozeAndUnsnooze(t *testing.T) {
	for _, platform := range []string{"opencode", "r-machine:opencode"} {
		t.Run(platform, func(t *testing.T) {
			srv, reg := newSessionsTestServer(t)
			// Busy: activity never ends a snooze, so it is not deferred.
			archiveTarget(t, reg, platform, func(int) db.SessionStatus { return db.StatusBusy })
			svc := sessionMCPService{srv}
			until := time.Now().Add(time.Hour).Truncate(time.Second)
			got, err := svc.SnoozeSession(t.Context(), platform, "target", until.In(time.FixedZone("", 3600)))
			want := internalmcp.SnoozedSession{Platform: platform, SessionID: "target", Snoozed: true, Until: until.UTC().Format(time.RFC3339)}
			if err != nil || got != want || snoozedUntil(t, srv, platform) != until.UnixMilli() {
				t.Fatalf("snooze = %#v, %v", got, err)
			}
			if platform == "opencode" {
				srv.onSessionIdle(platform, "target")
				if snoozedUntil(t, srv, platform) == 0 {
					t.Fatal("the end of the turn ended the snooze")
				}
			}
			got, err = svc.UnsnoozeSession(t.Context(), platform, "target")
			if err != nil || got != (internalmcp.SnoozedSession{Platform: platform, SessionID: "target"}) {
				t.Fatalf("unsnooze = %#v, %v", got, err)
			}
			if _, archived := archivedStamp(t, srv, platform); archived {
				t.Fatal("still hidden after unsnooze")
			}
		})
	}
}

// Ocman still shows a snoozed session its platform has deleted, so only the
// stored read can find it.
func TestMCPUnsnoozeSessionDeletedByItsPlatform(t *testing.T) {
	srv, p := superviseFixture(t, "opencode", db.StatusDone)
	p.err = platforms.ErrNotFound
	p.SessionFn = func(id string) (*platforms.SessionDetail, error) {
		return &platforms.SessionDetail{Session: &db.Session{ID: id}}, nil
	}
	svc := sessionMCPService{srv}
	if _, err := svc.SnoozeSession(t.Context(), "opencode", "target", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("snooze = %v", err)
	}
	if _, err := svc.UnsnoozeSession(t.Context(), "opencode", "target"); err != nil || snoozedUntil(t, srv, "opencode") != 0 {
		t.Fatalf("unsnooze = %v", err)
	}
}

type deadlinePlatform struct {
	platforms.Platform
	unbounded bool
}

func (p *deadlinePlatform) Session(ctx context.Context, id string, limit, offset int) (*platforms.SessionDetail, error) {
	if _, ok := ctx.Deadline(); !ok {
		p.unbounded = true
	}
	return p.Platform.Session(ctx, id, limit, offset)
}

// Unsnoozing reads the owner under the lock every archive needs, so a machine
// that does not answer must not hold it.
func TestMCPUnsnoozeBoundsTheOwnerRead(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	archiveTarget(t, reg, "r-machine:opencode", func(int) db.SessionStatus { return db.StatusDone })
	svc := sessionMCPService{srv}
	if _, err := svc.SnoozeSession(t.Context(), "r-machine:opencode", "target", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := srv.stateDB.ArchiveProject(t.Context(), "", "/elsewhere"); err != nil {
		t.Fatal(err)
	}
	inner, _ := reg.Get("r-machine:opencode")
	p := &deadlinePlatform{Platform: inner}
	reg.Register(p)
	if _, err := svc.UnsnoozeSession(t.Context(), "r-machine:opencode", "target"); err != nil {
		t.Fatal(err)
	}
	if p.unbounded {
		t.Fatal("the owner read has no deadline")
	}
}

func TestMCPSnoozeRefusals(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	archiveTarget(t, reg, "opencode", func(int) db.SessionStatus { return db.StatusDone })
	svc := sessionMCPService{srv}
	later := time.Now().Add(time.Hour)
	for _, test := range []struct {
		platform, id string
		until        time.Time
		want         error
	}{
		{"opencode", "target", time.Now().Add(-time.Second), internalmcp.ErrSnoozeNotFuture},
		{"opencode", "missing", later, platforms.ErrNotFound},
		{"r-gone:opencode", "target", later, platforms.ErrRemoteOffline},
	} {
		if _, err := svc.SnoozeSession(t.Context(), test.platform, test.id, test.until); !errors.Is(err, test.want) {
			t.Fatalf("%+v: snooze = %v", test, err)
		}
	}
	if _, err := svc.UnsnoozeSession(t.Context(), "r-gone:opencode", "target"); !errors.Is(err, platforms.ErrRemoteOffline) {
		t.Fatalf("unsnooze = %v", err)
	}
	// An archive is not a snooze, so unsnooze leaves it alone.
	if _, err := svc.SetSessionArchived(t.Context(), "opencode", "target", true); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UnsnoozeSession(t.Context(), "opencode", "target"); err != nil {
		t.Fatal(err)
	}
	if _, archived := archivedStamp(t, srv, "opencode"); !archived {
		t.Fatal("unsnooze unarchived a session that was not snoozed")
	}
}

// An archive still waiting for the turn to end would cancel a later snooze.
// A snooze that was not saved replaces nothing.
func TestFailedSnoozeKeepsDeferredArchive(t *testing.T) {
	srv, reg := newSessionsTestServer(t)
	archiveTarget(t, reg, "opencode", func(int) db.SessionStatus { return db.StatusBusy })
	if got, err := (sessionMCPService{srv}).SetSessionArchived(t.Context(), "opencode", "target", true); err != nil || !got.Deferred {
		t.Fatalf("archive = %#v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := srv.snoozeModule().Snooze(ctx, "opencode", "target", time.Now().Add(time.Hour).UnixMilli()); err == nil {
		t.Fatal("snooze succeeded without a usable context")
	}
	srv.onSessionIdle("opencode", "target")
	if _, archived := archivedStamp(t, srv, "opencode"); !archived {
		t.Fatal("the failed snooze dropped the pending archive")
	}
}

func TestSnoozeSupersedesDeferredArchive(t *testing.T) {
	until := time.Now().Add(time.Hour)
	for name, snooze := range map[string]func(*Server) error{
		"tool": func(srv *Server) error {
			_, err := sessionMCPService{srv}.SnoozeSession(context.Background(), "opencode", "target", until)
			return err
		},
		"route": func(srv *Server) error {
			body, _ := json.Marshal(map[string]any{"platform": "opencode", "sessionId": "target", "until": until.UnixMilli()})
			w := httptest.NewRecorder()
			serveModule(srv, srv.snoozeModule(), w, httptest.NewRequest(http.MethodPost, "/api/session/snooze", strings.NewReader(string(body))))
			if w.Code != http.StatusOK {
				return errors.New(w.Body.String())
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, reg := newSessionsTestServer(t)
			archiveTarget(t, reg, "opencode", func(int) db.SessionStatus { return db.StatusBusy })
			if got, err := (sessionMCPService{srv}).SetSessionArchived(t.Context(), "opencode", "target", true); err != nil || !got.Deferred {
				t.Fatalf("archive = %#v, %v", got, err)
			}
			if err := snooze(srv); err != nil {
				t.Fatal(err)
			}
			srv.onSessionIdle("opencode", "target")
			if snoozedUntil(t, srv, "opencode") != until.UnixMilli() {
				t.Fatal("a superseded archive cancelled the snooze")
			}
		})
	}
}
