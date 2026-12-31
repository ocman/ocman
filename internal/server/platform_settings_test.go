package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/queuesvc"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

type authoritativeReloadPlatform struct{ *fakePlatform }

func (authoritativeReloadPlatform) ReloadIdle(context.Context) (bool, error) {
	return false, errors.New("project status unavailable")
}

func TestConfigReloadUsesAuthoritativeStatusDespiteSuccessfulBrowsing(t *testing.T) {
	srv, _ := startTestServer(t, nil)
	srv.registry = platforms.NewRegistry()
	srv.registry.Register(authoritativeReloadPlatform{&fakePlatform{PlatformID: "claudecode", SessionList: []db.Session{{Status: db.StatusDone}}}})
	if idle, err := srv.configIdle(t.Context()); idle || err == nil {
		t.Fatalf("browsing hid project-status error: idle=%v err=%v", idle, err)
	}
}

func TestConfigReloadWaitsForLocalTurnsPromptsAndQueue(t *testing.T) {
	srv, _ := startTestServer(t, nil)
	srv.registry = platforms.NewRegistry()
	local := &fakePlatform{PlatformID: "opencode"}
	srv.registry.Register(local)
	srv.registry.Register(&fakePlatform{PlatformID: "r-other:opencode", SessionList: []db.Session{{Status: db.StatusBusy}}})
	for _, session := range []db.Session{
		{Status: db.StatusBusy}, {Status: db.StatusLimited},
		{Status: db.StatusDone, PendingPermission: true}, {Status: db.StatusDone, PendingQuestion: true},
	} {
		local.SessionList = []db.Session{session}
		if idle, err := srv.configIdle(t.Context()); err != nil || idle {
			t.Fatalf("active session: %v %v", idle, err)
		}
	}
	local.SessionList = []db.Session{{Status: db.StatusDone}}
	local.SessionsErr = errors.New("read failed")
	if idle, err := srv.configIdle(t.Context()); idle || err == nil {
		t.Fatalf("uncertain: %v %v", idle, err)
	}
	local.SessionsErr = nil
	if idle, err := srv.configIdle(t.Context()); !idle || err != nil {
		t.Fatalf("settled: %v %v", idle, err)
	}
	if err := srv.stateDB.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "q", Platform: "opencode", SessionID: "s", Text: "follow-up"}); err != nil {
		t.Fatal(err)
	}
	if idle, err := srv.configIdle(t.Context()); idle || err != nil {
		t.Fatalf("queued: %v %v", idle, err)
	}
	if _, err := srv.stateDB.DeleteQueuedMessage(t.Context(), "q"); err != nil {
		t.Fatal(err)
	}
	if err := srv.stateDB.EnqueueMessage(t.Context(), state.QueuedMessage{ID: "q-remote", Platform: "r-other:opencode", SessionID: "s", Text: "follow-up"}); err != nil {
		t.Fatal(err)
	}
	if idle, err := srv.configIdle(t.Context()); !idle || err != nil {
		t.Fatalf("remote queue: %v %v", idle, err)
	}
	finish, err := srv.beginConfigTurn(t.Context(), "r-other:opencode")
	if err != nil {
		t.Fatal(err)
	}
	finish()
	_ = srv.stateDB.Close()
	if idle, err := srv.configIdle(t.Context()); idle || err == nil {
		t.Fatalf("closed store: %v %v", idle, err)
	}
}

// Named connections ignore platforms.enabled, so a legacy save must not claim
// an activation that never happens.
func TestLegacyPlatformSaveRejectedWhileNamedConnectionsAuthoritative(t *testing.T) {
	core := statetest.Open(t, ModuleSchemas()...)
	store := platformconnections.New(core)
	if _, err := store.Initialize(t.Context(), platformconnections.Seed{}); err != nil {
		t.Fatal(err)
	}
	reloads := 0
	s := New(nil, core, "127.0.0.1:0", platforms.NewRegistry(), nil)
	s.connections, s.connectionStore = platformconnections.NewRouter(store), store
	s.WithConfigReload(func() { reloads++ }, []string{"opencode", "claudecode"})
	mux, err := s.routes()
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"opencode", "claudecode", "codex", "antigravity", "grok", "junie", "kiro", "copilot"} {
		r := httptest.NewRequest(http.MethodPost, "/api/settings/platforms", strings.NewReader(`{"enabled":["`+kind+`"]}`))
		r.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Platform connections") {
			t.Fatalf("%s save: %d %s", kind, w.Code, w.Body.String())
		}
	}
	if _, saved, err := core.GetSetting(t.Context(), "platforms.enabled"); err != nil || saved {
		t.Fatalf("legacy selection written: %v %v", saved, err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/settings/platforms", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `"reloadPending":true`) || reloads != 0 {
		t.Fatalf("get: %d %s reloads=%d", w.Code, w.Body.String(), reloads)
	}
}

func TestRebasedQueueDrainsDuringPlatformReload(t *testing.T) {
	srv, _ := startTestServer(t, nil)
	srv.registry = platforms.NewRegistry()
	sent := 0
	p := &fakePlatform{PlatformID: "opencode",
		SessionFn: func(id string) (*platforms.SessionDetail, error) {
			return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo", Status: db.StatusDone}}, nil
		},
		SendMessageFn: func(platforms.SendMessageRequest) error { sent++; return nil },
	}
	srv.registry.Register(p)
	srv.WithConfigReload(func() {}, []string{"opencode", "claudecode"})
	req := platforms.SendMessageRequest{SessionID: "s", Message: "existing", Model: "provider/model"}
	if err := srv.queueSvc().Enqueue(t.Context(), "opencode", true, req); err != nil {
		t.Fatal(err)
	}
	direct, err := srv.prepareSendNow(t.Context(), "opencode", req)
	if err != nil {
		t.Fatal(err)
	}
	mux, err := srv.routes()
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/settings/platforms", strings.NewReader(`{"enabled":["claudecode"]}`))
	r.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if err := direct(t.Context()); !errors.Is(err, platforms.ErrBusy) {
		t.Fatalf("prepared direct send admitted: %v", err)
	}
	if err := srv.queueSvc().Enqueue(t.Context(), "opencode", true, req); !errors.Is(err, platforms.ErrBusy) {
		t.Fatalf("new queued send admitted: %v", err)
	}
	srv.queueSvc().Flush(t.Context(), "opencode", "s")
	if sent != 1 {
		t.Fatalf("existing queue sent %d times, want 1", sent)
	}
	if _, err := srv.prepareQueuedSend(t.Context(), "missing", req); err == nil {
		t.Fatal("unknown platform prepared")
	}
}

func TestConnectionActivationPreservesQueuedMessagesAcrossReload(t *testing.T) {
	core := statetest.Open(t, ModuleSchemas()...)
	receipts := queuesvc.NewDeliveryReceipts()
	srv := New(nil, core, "127.0.0.1:0", platforms.NewRegistry(), nil).WithQueueDeliveryReceipts(receipts)
	sent := 0
	local := &fakePlatform{
		PlatformID: "opencode",
		SessionFn: func(id string) (*platforms.SessionDetail, error) {
			return &platforms.SessionDetail{Session: &db.Session{ID: id, Directory: "/repo", Status: db.StatusDone}}, nil
		},
		SendMessageFn: func(platforms.SendMessageRequest) error { sent++; return nil },
	}
	srv.registry.Register(local)
	reloaded := false
	srv.WithConfigReload(func() { reloaded = true }, nil)
	ctx := t.Context()
	message := state.QueuedMessage{ID: "held", Platform: "opencode", SessionID: "s", Text: "follow-up"}
	if err := srv.stateDB.EnqueueMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	delivered := state.QueuedMessage{ID: "sent", Platform: "opencode", SessionID: "delivered", Text: "already sent"}
	if err := core.EnqueueMessage(ctx, delivered); err != nil {
		t.Fatal(err)
	}
	if _, err := core.SQL().ExecContext(ctx, `CREATE TRIGGER reject_receipt BEFORE DELETE ON queued_message
		WHEN OLD.id = 'sent' BEGIN SELECT RAISE(FAIL, 'test receipt failure'); END`); err != nil {
		t.Fatal(err)
	}
	srv.queueSvc().Flush(ctx, delivered.Platform, delivered.SessionID)
	if rows, err := srv.queueSvc().List(ctx, delivered.Platform, delivered.SessionID); err != nil || len(rows) != 1 || sent != 1 {
		t.Fatalf("receipt failure fixture: rows=%v sends=%d err=%v", rows, sent, err)
	}
	if !srv.platformSettingsModule().RequestConnectionReload("cnx_new") {
		t.Fatal("connection activation refused")
	}
	if idle, err := srv.configIdle(ctx); err != nil || !idle {
		t.Fatalf("durable queue blocked activation: idle=%v err=%v", idle, err)
	}
	for _, active := range []db.Session{
		{Status: db.StatusBusy},
		{Status: db.StatusDone, PendingQuestion: true},
	} {
		local.SessionList = []db.Session{active}
		if idle, err := srv.configIdle(ctx); err != nil || idle {
			t.Fatalf("active turn or prompt did not block activation: idle=%v err=%v", idle, err)
		}
	}
	local.SessionList = nil
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	srv.platformSettingsModule().Run(ctx)
	if !reloaded {
		t.Fatal("connection activation did not request a reload")
	}
	next := New(nil, core, "127.0.0.1:0", srv.registry, nil).WithQueueDeliveryReceipts(receipts)
	if rows, err := next.queueSvc().List(ctx, message.Platform, message.SessionID); err != nil || len(rows) != 1 || rows[0].ID != message.ID {
		t.Fatalf("queue changed after activation: %v %v", rows, err)
	}
	if _, err := core.SQL().ExecContext(ctx, "DROP TRIGGER reject_receipt"); err != nil {
		t.Fatal(err)
	}
	next.queueSvc().Flush(ctx, delivered.Platform, delivered.SessionID)
	if rows, err := next.queueSvc().List(ctx, delivered.Platform, delivered.SessionID); err != nil || len(rows) != 0 || sent != 1 {
		t.Fatalf("replacement retried delivery instead of its receipt: rows=%v sends=%d err=%v", rows, sent, err)
	}
}
