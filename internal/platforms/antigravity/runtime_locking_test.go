package antigravity

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func serveTestSupervisor(t *testing.T, p *Platform, hello func()) string {
	t.Helper()
	return serveTestSupervisorWith(t, p, hello, nil)
}

func serveTestSupervisorWith(t *testing.T, p *Platform, hello func(), sent chan<- struct{}) string {
	t.Helper()
	listen, err := net.Listen("unix", filepath.Join(testutil.ShortTempDir(t, "agl-"), "s"))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /hello":
		case "POST /sessions/" + managedID + "/send":
			if sent == nil {
				http.NotFound(w, r)
				return
			}
			sent <- struct{}{}
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			http.NotFound(w, r)
			return
		}
		if hello != nil {
			hello()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(providerprotocol.Hello{ProtocolVersion: providerprotocol.CurrentVersion, PlatformID: ID, CLIVersion: "old", Capabilities: providerprotocol.Capabilities{Capabilities: p.Capabilities()}})
	})}
	go func() { _ = server.Serve(listen) }()
	t.Cleanup(func() { _ = server.Close() })
	return "unix://" + listen.Addr().String()
}

// holdEnsure takes the ensure lock as a recovery draining an old supervisor
// would, and releases it at cleanup.
func holdEnsure(t *testing.T, p *Platform) {
	t.Helper()
	if err := p.runtime.lockEnsure(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.runtime.unlockEnsure)
}

func within(t *testing.T, name string, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not return promptly", name)
		return nil
	}
}

func TestDrainingSupervisorRejectsNewTurnsAsBusy(t *testing.T) {
	p, _ := newTestPlatform(t)
	bindTestConversation(t, p)
	ctx := t.Context()
	if _, err := p.runtime.attach(ctx, serveTestSupervisor(t, p, nil), true, false); err != nil {
		t.Fatal(err)
	}
	holdEnsure(t, p)
	if err := within(t, "SendMessage", func() error {
		return p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: managedID, Message: "Continue"})
	}); !errors.Is(err, platforms.ErrBusy) {
		t.Fatalf("draining send: %v", err)
	}
	if err := within(t, "CreateSession", func() error {
		_, err := p.CreateSession(ctx, platforms.CreateSessionRequest{Directory: "/workspace"})
		return err
	}); !errors.Is(err, platforms.ErrBusy) {
		t.Fatalf("draining create: %v", err)
	}
}

// An interrupted drain (its ensure was cancelled or Drain failed) leaves
// draining set with no ensure running; the next send must retry replacement.
func TestInterruptedDrainRetriesReplacementOnSend(t *testing.T) {
	p, _ := newTestPlatform(t)
	bindTestConversation(t, p)
	ctx := t.Context()
	sent := make(chan struct{}, 1)
	endpoint := serveTestSupervisorWith(t, p, nil, sent)
	identity := sha256.Sum256([]byte(p.runtime.manager.Runtime.Identity()))
	if err := p.runtime.manager.State.UpsertManagedProvider(ctx, ID, p.runtime.root, state.ManagedInstance{
		RuntimeID: fmt.Sprintf("antigravity-test-%x-existing", identity[:3]), Endpoint: endpoint, Kind: ocruntime.KindProviderTmux,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.runtime.attach(ctx, endpoint, true, false); err != nil {
		t.Fatal(err)
	}
	if err := within(t, "SendMessage", func() error {
		return p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: managedID, Message: "Continue"})
	}); err != nil {
		t.Fatalf("send after interrupted drain: %v", err)
	}
	select {
	case <-sent:
	default:
		t.Fatal("send was not delivered to the replacement")
	}
	if p.serving() == nil {
		t.Fatal("replacement was not attached as serving")
	}
}

func TestEnsureWaitHonorsCancellation(t *testing.T) {
	p, _ := newTestPlatform(t)
	holdEnsure(t, p)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := within(t, "EnsureRuntime", func() error {
		_, err := p.EnsureRuntime(ctx, "/workspace")
		return err
	}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled ensure: %v", err)
	}
}

func TestAttachDoesNotHoldStateLockWhileDialing(t *testing.T) {
	p, _ := newTestPlatform(t)
	entered, release := make(chan struct{}), make(chan struct{})
	endpoint := serveTestSupervisor(t, p, func() {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	})
	attached := make(chan error, 1)
	go func() {
		_, err := p.runtime.attach(t.Context(), endpoint, false, true)
		attached <- err
	}()
	<-entered
	err := within(t, "current", func() error {
		if p.current() != nil {
			return errors.New("adapter attached before hello completed")
		}
		return nil
	})
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-attached; err != nil || p.current() == nil {
		t.Fatalf("attach: %v", err)
	}
}

func TestEnrichStoredSessionsLogsUnreadableBindings(t *testing.T) {
	p, _ := newTestPlatform(t)
	bindTestConversation(t, p)
	matches, err := filepath.Glob(filepath.Join(p.runtime.stateDir, "managed-*", managedID+".json"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("binding: %v %v", matches, err)
	}
	if err := os.Remove(matches[0]); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(matches[0], 0o700); err != nil {
		t.Fatal(err)
	}
	logger := log.StandardLogger()
	oldHooks := logger.ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { logger.ReplaceHooks(oldHooks) })
	hook := logtest.NewLocal(logger)
	rows := []db.Session{{ID: managedID}}
	for range 3 {
		if err := p.EnrichStoredSessions(t.Context(), rows, nil); err != nil {
			t.Fatal(err)
		}
	}
	entries := hook.AllEntries()
	if len(entries) != 1 || entries[0].Level != log.WarnLevel || entries[0].Data["session_id"] != managedID || entries[0].Data[log.ErrorKey] == nil {
		t.Fatalf("binding read failures must be logged once per session: %+v", entries)
	}
	// Once the binding reads again, a later failure is reported anew.
	if err := os.Remove(matches[0]); err != nil {
		t.Fatal(err)
	}
	if err := p.EnrichStoredSessions(t.Context(), rows, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(matches[0], 0o700); err != nil {
		t.Fatal(err)
	}
	if err := p.EnrichStoredSessions(t.Context(), rows, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(hook.AllEntries()); n != 2 {
		t.Fatalf("recurring binding failure after recovery: %d entries", n)
	}
	if rows[0].LiveConnection {
		t.Fatalf("unreadable binding enriched as managed: %+v", rows[0])
	}
}
