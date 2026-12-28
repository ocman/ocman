package codexprovider

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	"github.com/ocman/ocman/internal/platforms/codex/acptest"
	"github.com/ocman/ocman/internal/platforms/codex/appserver/codextest"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func upgradeHarness(t *testing.T) (*harness, string, func()) {
	t.Helper()
	root := t.TempDir()
	visible := filepath.Join(root, "codex")
	install := func(version string) string {
		dir := filepath.Join(root, version)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"codex", "codex-code-mode-host"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(version), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(filepath.Join(dir, "codex"), visible+".next"); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(visible+".next", visible); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	old := install("v1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "state.json")
	t.Setenv("FAKE_CODEX", "1")
	t.Setenv("FAKE_CODEX_ACP_STATE", state)
	t.Setenv("FAKE_CODEX_ACP_CHECK_HOST", "1")
	h := newHarness(t, func(s *codextest.Server) {
		scripted(s)
		acptest.ConfigureNative(s, state)
	}, Options{CLI: visible, ACPCommand: acpexec.Command{Executable: exe}, Home: t.TempDir()})
	return h, state, func() {
		install("v2")
		if err := os.RemoveAll(old); err != nil {
			t.Fatal(err)
		}
	}
}

func TestACPResumesConversationAfterCodexUpgrade(t *testing.T) {
	h, state, upgrade := upgradeHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "before upgrade"})
	h.next("session.idle", nil)
	upgrade()
	sendACP(t, h, platforms.SendMessageRequest{Message: "after upgrade"})
	h.next("session.idle", nil)
	s := acptest.ReadState(state)
	if !slices.Contains(s.Calls, "session/resume") || len(s.Turns) != 2 || s.Turns[1].Status != "completed" {
		t.Fatalf("existing thread did not complete on the new installation: turns=%+v calls=%v", s.Turns, s.Calls)
	}
}

func TestACPRefreshesAfterCodexIsReplacedAtTheSamePath(t *testing.T) {
	h, state, _ := upgradeHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "before upgrade"})
	h.next("session.idle", nil)
	cli := h.b.opts.CLI
	target, err := filepath.EvalSymlinks(cli)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(target, target+".old"); err != nil {
		t.Fatal(err)
	}
	var response providerprotocol.Error
	if code := h.call("POST", "/sessions/thr/send", platforms.SendMessageRequest{Message: "during upgrade"}, &response); code != http.StatusServiceUnavailable || !strings.Contains(response.Message, "finish installing Codex") {
		t.Fatalf("send with missing installation = %d %+v", code, response)
	}
	if err := os.WriteFile(target, []byte("v2"), 0o700); err != nil {
		t.Fatal(err)
	}
	sendACP(t, h, platforms.SendMessageRequest{Message: "after upgrade"})
	h.next("session.idle", nil)
	s := acptest.ReadState(state)
	if len(s.Turns) != 2 || !slices.Contains(s.Calls, "session/resume") {
		t.Fatalf("same-path replacement did not reload runtime: turns=%+v calls=%v", s.Turns, s.Calls)
	}
}

func TestACPUpgradeLetsUserPauseNativeGoalBeforeReplacingAdapter(t *testing.T) {
	h, state, upgrade := upgradeHarness(t)
	writeGoal(t, state, "active")
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "start turn"})
	h.next("session.idle", nil)
	upgrade()
	var response providerprotocol.Error
	if code := h.call("POST", "/sessions/thr/send", platforms.SendMessageRequest{Message: "after upgrade"}, &response); code != http.StatusConflict || !strings.Contains(response.Message, "Codex was updated") {
		t.Fatalf("send with active goal = %d %+v", code, response)
	}
	if code := h.call("POST", "/sessions/thr/native-work", providerprotocol.StopNativeWorkRequest{IDs: []string{goalWorkID}}, nil); code != http.StatusNoContent {
		t.Fatalf("pausing goal during upgrade = %d", code)
	}
	sendACP(t, h, platforms.SendMessageRequest{Message: "after pause"})
	h.next("session.idle", nil)
	s := acptest.ReadState(state)
	if s.Goal == nil || s.Goal.Status != "paused" || len(s.Turns) != 2 || s.Turns[1].Status != "completed" {
		t.Fatalf("send did not recover after pausing native work: %+v", s)
	}
}

func TestACPUpgradeDoesNotInterruptOrReplayAdmittedTurn(t *testing.T) {
	t.Setenv("FAKE_CODEX_APPROVAL", "1")
	h, state, upgrade := upgradeHarness(t)
	createACP(t, h)
	sendACP(t, h, platforms.SendMessageRequest{Message: "start turn"})
	permission := h.next("permission.asked", nil)
	upgrade()
	var response any
	if code := h.call("POST", "/sessions", platforms.CreateSessionRequest{Directory: "/repo"}, &response); code != http.StatusConflict {
		t.Fatalf("create during upgrade = %d %+v, want conflict", code, response)
	}
	if code := h.call("POST", "/permissions/"+permission["id"].(string)+"/reply", platforms.RespondPermissionRequest{Reply: "once"}, nil); code != http.StatusNoContent {
		t.Fatalf("reply after upgrade = %d", code)
	}
	h.next("message.updated", func(p map[string]any) bool {
		failure, _ := info(p)["error"].(map[string]any)
		data, _ := failure["data"].(map[string]any)
		message, _ := data["message"].(string)
		return strings.Contains(message, "Codex installation changed during this turn")
	})
	h.next("session.idle", nil)
	s := acptest.ReadState(state)
	if calls := s.Calls; slices.Contains(calls, "session/resume") || len(s.Turns) != 1 {
		t.Fatalf("interrupted turn was replayed: %v", calls)
	}
	sendACP(t, h, platforms.SendMessageRequest{Message: "explicit follow-up"})
	permission = h.next("permission.asked", nil)
	if code := h.call("POST", "/permissions/"+permission["id"].(string)+"/reply", platforms.RespondPermissionRequest{Reply: "once"}, nil); code != http.StatusNoContent {
		t.Fatalf("reply on new worker = %d", code)
	}
	h.next("session.idle", nil)
	s = acptest.ReadState(state)
	if len(s.Turns) != 2 || s.Turns[1].Status != "completed" || !slices.Contains(s.Calls, "session/resume") {
		t.Fatalf("explicit follow-up did not complete on the new installation: turns=%+v calls=%v", s.Turns, s.Calls)
	}
}
