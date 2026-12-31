package codexprovider

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/platforms/codex/acptest"
	"github.com/ocman/ocman/internal/platforms/codex/appserver/codextest"
	"github.com/ocman/ocman/internal/testutil"
)

// adapterHarness runs the fake adapter through a launcher script, which
// upgrade replaces the way pnpm does.
func adapterHarness(t *testing.T) (h *harness, state, launcher string, upgrade func()) {
	t.Helper()
	root := t.TempDir()
	launcher, state = filepath.Join(root, "codex-acp"), filepath.Join(root, "state.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	install := func() { testutil.WriteScript(t, launcher+".new", "#!/bin/sh\nexec '"+exe+"' \"$@\"\n") }
	upgrade = func() {
		install()
		if err := os.Rename(launcher+".new", launcher); err != nil {
			t.Fatal(err)
		}
	}
	upgrade()
	t.Setenv("FAKE_CODEX", "1")
	t.Setenv("FAKE_CODEX_ACP_STATE", state)
	h = newHarness(t, func(s *codextest.Server) {
		scripted(s)
		acptest.ConfigureNative(s, state)
	}, Options{ACPCommand: acpexec.Command{Executable: launcher}, Home: t.TempDir()})
	return h, state, launcher, upgrade
}

func adapterClient(h *harness) *acpexec.Client {
	h.b.acp.mu.Lock()
	defer h.b.acp.mu.Unlock()
	return h.b.acp.client
}

func TestACPLoadsUpgradedAdapterWhenIdle(t *testing.T) {
	h, state, launcher, upgrade := adapterHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "before upgrade"})
	h.next("session.idle", nil)
	old := adapterClient(h)

	// pnpm removes the launcher before it writes the new one.
	if err := os.Rename(launcher, launcher+".old"); err != nil {
		t.Fatal(err)
	}
	sendACP(t, h, platforms.SendMessageRequest{Message: "during upgrade"})
	h.next("session.idle", nil)
	if adapterClient(h) != old {
		t.Fatal("a missing launcher replaced a working adapter")
	}

	upgrade()
	sendACP(t, h, platforms.SendMessageRequest{Message: "after upgrade"})
	h.next("session.idle", nil)
	s := acptest.ReadState(state)
	if adapterClient(h) == old || !slices.Contains(s.Calls, "session/resume") || len(s.Turns) != 3 || s.Turns[2].Status != "completed" {
		t.Fatalf("conversation did not continue on the new adapter: turns=%+v calls=%v", s.Turns, s.Calls)
	}
}

func TestACPAdapterUpgradeNeverRefusesWork(t *testing.T) {
	t.Setenv("FAKE_CODEX_APPROVAL", "1")
	h, _, _, upgrade := adapterHarness(t)
	createACP(t, h)
	old := adapterClient(h)
	upgrade()
	// The thread has no turn yet, so only the old adapter knows it.
	sendACP(t, h, platforms.SendMessageRequest{Message: "start turn"})
	permission := h.next("permission.asked", nil)
	if code := h.call("POST", "/sessions", platforms.CreateSessionRequest{Directory: "/repo"}, nil); code != http.StatusOK {
		t.Fatalf("create while another session works = %d", code)
	}
	if adapterClient(h) != old {
		t.Fatal("replaced the adapter during a turn")
	}
	if code := h.call("POST", "/permissions/"+permission["id"].(string)+"/reply", platforms.RespondPermissionRequest{Reply: "once"}, nil); code != http.StatusNoContent {
		t.Fatalf("reply after upgrade = %d", code)
	}
	h.next("session.idle", nil)
}

func TestACPKeepsWorkingAdapterWhenNewOneFails(t *testing.T) {
	for name, script := range map[string]string{
		"exits":     "exit 1",
		"no resume": `read -r line; echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{}}}'; cat >/dev/null`,
	} {
		t.Run(name, func(t *testing.T) {
			h, state, launcher, upgrade := adapterHarness(t)
			createACP(t, h)
			sendACP(t, h, platforms.SendMessageRequest{Message: "before upgrade"})
			h.next("session.idle", nil)
			old := adapterClient(h)
			starts := launcher + ".starts"
			testutil.WriteScript(t, launcher+".new", "#!/bin/sh\necho start >> '"+starts+"'\n"+script+"\n")
			if err := os.Rename(launcher+".new", launcher); err != nil {
				t.Fatal(err)
			}
			for _, message := range []string{"first", "second"} {
				sendACP(t, h, platforms.SendMessageRequest{Message: message})
				h.next("session.idle", nil)
			}
			if adapterClient(h) != old {
				t.Fatal("dropped the working adapter")
			}
			// A broken adapter must not slow down every message.
			if got, err := os.ReadFile(starts); err != nil || string(got) != "start\n" {
				t.Fatalf("starts = %q, %v", got, err)
			}
			upgrade()
			sendACP(t, h, platforms.SendMessageRequest{Message: "repaired"})
			h.next("session.idle", nil)
			if s := acptest.ReadState(state); adapterClient(h) == old || len(s.Turns) != 4 {
				t.Fatalf("repaired adapter not loaded: %+v", s.Turns)
			}
		})
	}
}

func TestACPKeepsAdapterWhenRequestEndsDuringHandoff(t *testing.T) {
	h, _, _, upgrade := adapterHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "before upgrade"})
	h.next("session.idle", nil)
	old := adapterClient(h)
	upgrade()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, release, err := h.b.acp.acquire(ctx, false); err == nil {
		release()
	}
	if adapterClient(h) != old {
		t.Fatal("a cancelled request dropped the working adapter")
	}
	select {
	case <-old.Done():
		t.Fatal("the working adapter was stopped")
	default:
	}
	// The next request still upgrades.
	sendACP(t, h, platforms.SendMessageRequest{Message: "after upgrade"})
	h.next("session.idle", nil)
	if adapterClient(h) == old {
		t.Fatal("adapter was not upgraded")
	}
}

// Codex continues an active goal by itself, also while a new adapter starts.
func TestACPKeepsAdapterWhenGoalStartsDuringHandoff(t *testing.T) {
	h, state, launcher, _ := adapterHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "before upgrade"})
	h.next("session.idle", nil)
	old := adapterClient(h)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pidFile, proceed := launcher+".pid", launcher+".proceed"
	testutil.WriteScript(t, launcher+".new", "#!/bin/sh\necho $$ > '"+pidFile+"'\nwhile [ ! -e '"+proceed+"' ]; do sleep 0.02; done\nexec '"+exe+"' \"$@\"\n")
	if err := os.Rename(launcher+".new", launcher); err != nil {
		t.Fatal(err)
	}
	acquire := func() error {
		_, release, err := h.b.acp.acquire(t.Context(), false)
		if err == nil {
			release()
		}
		return err
	}
	done := make(chan error, 1)
	go func() { done <- acquire() }()
	var candidate int
	for deadline := time.Now().Add(10 * time.Second); candidate == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the new adapter did not start")
		}
		if data, err := os.ReadFile(pidFile); err == nil {
			candidate, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
	}
	writeGoal(t, state, "active")
	if err := os.WriteFile(proceed, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if adapterClient(h) != old {
		t.Fatal("replaced the adapter while a goal runs")
	}
	select {
	case <-old.Done():
		t.Fatal("the working adapter was stopped")
	default:
	}
	for deadline := time.Now().Add(10 * time.Second); syscall.Kill(candidate, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the unused adapter still runs")
		}
	}
	// The next request upgrades once the goal is paused.
	writeGoal(t, state, "paused")
	if err := acquire(); err != nil {
		t.Fatal(err)
	}
	if adapterClient(h) == old {
		t.Fatal("adapter was not upgraded")
	}
}
