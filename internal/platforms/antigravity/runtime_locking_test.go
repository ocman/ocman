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
	"strings"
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
	return serveTestSupervisorOn(t, p, filepath.Join(testutil.ShortTempDir(t, "agl-"), "s"), hello, sent, nil)
}

func serveTestSupervisorOn(t *testing.T, p *Platform, socket string, hello func(), sent chan<- struct{}, drain func() bool) string {
	t.Helper()
	listen, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	return serveTestSupervisorAt(t, p, listen, hello, sent, drain)
}

// serveTestSupervisorAt serves a supervisor whose /drain reports drain().
func serveTestSupervisorAt(t *testing.T, p *Platform, listen net.Listener, hello func(), sent chan<- struct{}, drain func() bool) string {
	t.Helper()
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /hello":
		case "POST /drain":
			if drain == nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(providerprotocol.DrainState{Idle: drain()})
			return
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
// draining set with no ensure running; the next send must retry replacement
// and reach a new supervisor, never the draining one.
func TestInterruptedDrainRetriesReplacementOnSend(t *testing.T) {
	launches := installLaunchRecorder(t)
	p, _ := newTestPlatform(t)
	bindTestConversation(t, p)
	p.runtime.wg.Wait() // startup recovery found no supervisor
	ctx := t.Context()
	drained, release := make(chan struct{}, 8), make(chan struct{})
	staleSent := make(chan struct{}, 1)
	stale := serveTestSupervisorOn(t, p, filepath.Join(testutil.ShortTempDir(t, "agl-"), "s"), nil, staleSent, func() bool {
		drained <- struct{}{}
		select {
		case <-release:
			return true
		default:
			return false
		}
	})
	identity := sha256.Sum256([]byte(p.runtime.manager.Runtime.Identity()))
	staleIdentity := "000000"
	if fmt.Sprintf("%x", identity[:3]) == staleIdentity {
		staleIdentity = "ffffff"
	}
	if err := p.runtime.manager.State.UpsertManagedProvider(ctx, ID, p.runtime.root, state.ManagedInstance{
		RuntimeID: "antigravity-test-" + staleIdentity + "-old", Endpoint: stale, Kind: ocruntime.KindProviderTmux,
	}); err != nil {
		t.Fatal(err)
	}

	ensureCtx, cancel := context.WithCancel(ctx)
	ensured := make(chan error, 1)
	go func() {
		_, err := p.EnsureRuntime(ensureCtx, "/workspace")
		ensured <- err
	}()
	<-drained
	cancel()
	if err := <-ensured; !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted drain: %v", err)
	}
	if p.serving() != nil || p.current() == nil {
		t.Fatal("interrupted drain did not leave the stale supervisor draining")
	}

	close(release)
	replacementSent := make(chan struct{}, 1)
	replacement := make(chan string, 1)
	go func() {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if data, err := os.ReadFile(launches); err == nil && strings.HasSuffix(string(data), "\n") {
				listen, err := net.Listen("unix", strings.TrimSpace(string(data)))
				if err != nil {
					t.Error(err)
					break
				}
				replacement <- serveTestSupervisorAt(t, p, listen, nil, replacementSent, nil)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		replacement <- ""
	}()
	if err := p.SendMessage(ctx, platforms.SendMessageRequest{SessionID: managedID, Message: "Continue"}); err != nil {
		t.Fatalf("send after interrupted drain: %v", err)
	}
	endpoint := <-replacement
	select {
	case <-replacementSent:
	default:
		t.Fatal("send was not delivered to the replacement")
	}
	select {
	case <-staleSent:
		t.Fatal("send reached the draining supervisor")
	default:
	}
	p.runtime.mu.Lock()
	attached := p.runtime.endpoint
	p.runtime.mu.Unlock()
	if endpoint == "" || endpoint == stale || attached != endpoint || p.serving() == nil {
		t.Fatalf("replacement %q not attached as serving (attached %q, stale %q)", endpoint, attached, stale)
	}
}

// installLaunchRecorder puts a fake tmux on PATH that records each launched
// supervisor's socket path instead of starting a process.
func installLaunchRecorder(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	launches := filepath.Join(bin, "launches")
	testutil.WriteScript(t, filepath.Join(bin, "tmux"), `#!/bin/sh
case " $* " in
*" new-session "*)
	while [ $# -gt 1 ]; do
		[ "$1" = "--socket" ] && printf '%s\n' "$2" >> "$OCMAN_TEST_LAUNCHES"
		shift
	done ;;
*" has-session "*) exit 1 ;;
esac
exit 0
`)
	t.Setenv("OCMAN_TEST_LAUNCHES", launches)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return launches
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
