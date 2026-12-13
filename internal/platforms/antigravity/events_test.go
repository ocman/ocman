package antigravity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/testutil"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

// installRuntimeTools puts stand-ins for agy and tmux on PATH so the
// runtime counts as available without launching anything.
func installRuntimeTools(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	for _, name := range []string{"agy", "tmux"} {
		testutil.WriteScript(t, filepath.Join(bin, name), "#!/bin/sh\nexit 0\n")
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// registerEventSupervisor records a running supervisor that streams one
// status frame for the managed session.
func registerEventSupervisor(t *testing.T, p *Platform) (string, <-chan string) {
	t.Helper()
	requests := make(chan string, 16)
	listen, err := net.Listen("unix", filepath.Join(testutil.ShortTempDir(t, "age-"), "s"))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case requests <- r.URL.Path:
		default:
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /hello":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(providerprotocol.Hello{ProtocolVersion: providerprotocol.CurrentVersion, PlatformID: ID, CLIVersion: "test", Capabilities: providerprotocol.Capabilities{Capabilities: p.Capabilities()}})
		case "GET /events":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "id: 1\ndata: {\"type\":\"session.status\",\"properties\":{\"sessionID\":\""+managedID+"\",\"status\":{\"type\":\"idle\"}}}\n\n")
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = server.Serve(listen) }()
	t.Cleanup(func() { _ = server.Close() })
	identity := sha256.Sum256([]byte(p.runtime.manager.Runtime.Identity()))
	endpoint := "unix://" + listen.Addr().String()
	if err := p.runtime.manager.State.UpsertManagedProvider(t.Context(), ID, p.runtime.root, state.ManagedInstance{
		RuntimeID: fmt.Sprintf("antigravity-test-%x-events", identity[:3]), Endpoint: endpoint, Kind: ocruntime.KindProviderTmux,
	}); err != nil {
		t.Fatal(err)
	}
	return endpoint, requests
}

// After a restart no supervisor is attached until something needs one. A
// session Ocman created must still get live updates when its page opens.
func TestEventStreamAttachesSupervisorForManagedSessions(t *testing.T) {
	installRuntimeTools(t)
	p, _ := newTestPlatform(t)
	bindTestConversation(t, p)
	p.runtime.slot.Wait() // startup recovery ran before the supervisor was recorded
	registerEventSupervisor(t, p)
	if p.CachedSessionAvailable() || len(p.CachedSessionObservations()) != 0 {
		t.Fatal("sidebar reported a live supervisor before attachment")
	}
	if p.current() != nil {
		t.Fatal("supervisor attached before the stream opened")
	}
	var out bytes.Buffer
	if err := p.ProxyEvents(t.Context(), managedID, &out, func() {}); err != nil {
		t.Fatalf("managed stream: %v", err)
	}
	if p.current() == nil || !strings.Contains(out.String(), managedID) {
		t.Fatalf("managed stream did not reach the supervisor: %q", out.String())
	}
	if !p.CachedSessionAvailable() || p.CachedSessionObservations() == nil {
		t.Fatal("sidebar cache unavailable after supervisor attachment")
	}
}

// Conversations from the standalone CLI are read-only: their stream stays
// open for history notifications but never launches a supervisor.
func TestEventStreamStaysIdleForStandaloneSessions(t *testing.T) {
	installRuntimeTools(t)
	p, _ := newTestPlatform(t)
	p.runtime.slot.Wait()
	registerEventSupervisor(t, p)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	if err := p.ProxyEvents(ctx, standaloneID, &out, func() {}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("standalone stream ended before its viewer left: %v", err)
	}
	if out.Len() != 0 || p.current() != nil {
		t.Fatalf("a read-only stream reached a supervisor: %q", out.String())
	}
}

// A supervisor that exited must not keep the stream on its dead socket.
func TestEventStreamReplacesAnExitedSupervisor(t *testing.T) {
	installRuntimeTools(t)
	p, _ := newTestPlatform(t)
	bindTestConversation(t, p)
	p.runtime.slot.Wait()
	exited := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(providerprotocol.Hello{ProtocolVersion: providerprotocol.CurrentVersion, PlatformID: ID, CLIVersion: "test", Capabilities: providerprotocol.Capabilities{Capabilities: p.Capabilities()}})
	})}
	listen, err := net.Listen("unix", filepath.Join(testutil.ShortTempDir(t, "agx-"), "s"))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = exited.Serve(listen) }()
	if _, err := p.runtime.attach(t.Context(), "unix://"+listen.Addr().String(), false, true); err != nil {
		t.Fatal(err)
	}
	_ = exited.Close()
	registerEventSupervisor(t, p)
	var out bytes.Buffer
	if err := p.ProxyEvents(t.Context(), managedID, &out, func() {}); err != nil || !strings.Contains(out.String(), managedID) {
		t.Fatalf("stream stayed on the exited supervisor: %q %v", out.String(), err)
	}
}

// A viewer leaving while its stream launches a supervisor must not strand the
// launch: the supervisor is still recorded and attached.
func TestEventStreamLaunchSurvivesViewerCancellation(t *testing.T) {
	installRuntimeTools(t)
	launches := installLaunchRecorder(t)
	p, _ := newTestPlatform(t)
	bindTestConversation(t, p)
	p.runtime.slot.Wait()
	ctx, cancel := context.WithCancel(t.Context())
	streamed := make(chan error, 1)
	go func() { streamed <- p.ProxyEvents(ctx, managedID, io.Discard, func() {}) }()
	var socket string
	for deadline := time.Now().Add(10 * time.Second); socket == ""; time.Sleep(10 * time.Millisecond) {
		if data, err := os.ReadFile(launches); err == nil && strings.HasSuffix(string(data), "\n") {
			socket = strings.TrimSpace(string(data))
		} else if time.Now().After(deadline) {
			t.Fatal("stream did not launch a supervisor")
		}
	}
	cancel()
	listen, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := serveTestSupervisorAt(t, p, listen, nil, nil, nil)
	select {
	case <-streamed:
	case <-time.After(15 * time.Second):
		t.Fatal("stream did not end after its viewer left")
	}
	recorded, found, err := p.runtime.manager.State.GetManagedProvider(t.Context(), ID, p.runtime.root)
	if err != nil || !found || recorded.Endpoint != endpoint {
		t.Fatalf("launched supervisor not recorded: %+v %v %v", recorded, found, err)
	}
	_, attached, _, _ := p.runtime.slot.State()
	if attached != endpoint {
		t.Fatalf("launched supervisor not attached: %q, want %q", attached, endpoint)
	}
}

// Owner state closes after the platform, so Close joins a running supervisor
// handoff instead of leaving it to record into a closed database.
func TestCloseJoinsARunningEnsure(t *testing.T) {
	p, _ := newTestPlatform(t)
	p.runtime.slot.Wait()
	if err := p.runtime.lockEnsure(t.Context()); err != nil {
		t.Fatal(err)
	}
	closed := make(chan struct{})
	go func() { p.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close returned while an ensure was still running")
	case <-time.After(100 * time.Millisecond):
	}
	p.runtime.unlockEnsure()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the ensure finished")
	}
	if err := within(t, "second Close", func() error { p.Close(); return nil }); err != nil {
		t.Fatal(err)
	}
}

// While an ensure drains the old supervisor, events still come from it.
func TestEventStreamUsesTheDrainingSupervisor(t *testing.T) {
	p, _ := newTestPlatform(t)
	bindTestConversation(t, p)
	p.runtime.slot.Wait()
	if _, err := p.runtime.attach(t.Context(), serveTestSupervisor(t, p, nil), true, false); err != nil {
		t.Fatal(err)
	}
	holdEnsure(t, p)
	a, err := p.eventAdapter(t.Context())
	if err != nil || a != p.current() {
		t.Fatalf("draining event adapter: %v", err)
	}
}

func TestEventStreamWithoutRuntimeToolsIsUnreachable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	p, _ := newTestPlatform(t)
	bindTestConversation(t, p)
	p.runtime.slot.Wait()
	if err := p.ProxyEvents(t.Context(), managedID, io.Discard, func() {}); !errors.Is(err, platforms.ErrPlatformUnreachable) {
		t.Fatalf("managed stream without agy: %v", err)
	}
}

func TestSessionAccessFollowsOwnership(t *testing.T) {
	installRuntimeTools(t)
	p, _ := newTestPlatform(t)
	bindTestConversation(t, p)
	ctx := t.Context()
	for _, tc := range []struct {
		id   string
		want platforms.SessionAccess
	}{{managedID, platforms.SessionWritable}, {standaloneID, platforms.SessionReadOnly}} {
		if got, err := p.SessionAccess(ctx, tc.id); err != nil || got != tc.want {
			t.Fatalf("%s access = %v, %v", tc.id, got, err)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if got, err := p.SessionAccess(ctx, managedID); err != nil || got != platforms.SessionUnavailable {
		t.Fatalf("managed session without tmux access = %v, %v", got, err)
	}
	standalone, err := New(filepath.Join(t.TempDir(), "standalone"))
	if err != nil {
		t.Fatal(err)
	}
	defer standalone.Close()
	if got, err := standalone.SessionAccess(ctx, managedID); err != nil || got != platforms.SessionReadOnly {
		t.Fatalf("history-only platform access = %v, %v", got, err)
	}
}

func TestSessionAccessReportsUnreadableBindings(t *testing.T) {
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
	for range 2 {
		if got, err := p.SessionAccess(t.Context(), managedID); err == nil || got == platforms.SessionReadOnly {
			t.Fatalf("unreadable binding access = %v, %v", got, err)
		}
	}
	if entries := hook.AllEntries(); len(entries) != 1 || entries[0].Data["session_id"] != managedID {
		t.Fatalf("unreadable binding must be logged once: %+v", entries)
	}
	if err := p.ProxyEvents(t.Context(), managedID, io.Discard, func() {}); err == nil {
		t.Fatal("unreadable binding streamed")
	}
}
