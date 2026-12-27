package codexprovider

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/platforms"
	acpexec "github.com/ocman/ocman/internal/platforms/acp"
	codexappserver "github.com/ocman/ocman/internal/platforms/codex/appserver"
	"github.com/ocman/ocman/internal/providerprotocol"
)

func childNotification(parent, child, state, stop string) acpexec.SubagentNotification {
	return acpexec.SubagentNotification{SessionID: parent, Update: acpexec.SubagentUpdate{SessionID: child,
		State: &acpexec.SubagentState{State: state, StopReason: stop}}}
}

func TestACPSubagentIdentityFailsClosed(t *testing.T) {
	h, _, notify := subagentHarness(t)
	for _, tc := range []struct{ parent, child string }{
		{"foreign", "thr:subagent:child"},
		{"thr", "child"},
		{"thr", "foreign:subagent:child"},
		{"thr", "thr:subagent:thr"},
		{"thr", "thr:subagent:%xx"},
		{"thr", "%xx:subagent:child"},
		{"thr", "thr:subagent:"},
		{"thr", "thr:subagent:grandchild"}, // Native parent is child, not thr.
	} {
		if err := h.b.acp.subagent(t.Context(), childNotification(tc.parent, tc.child, "running", "")); err == nil {
			t.Fatalf("accepted foreign or malformed ancestry: %+v", tc)
		}
	}
	notify("thr", "thr:subagent:child", "running")
	notify("thr:subagent:child", "thr:subagent:grandchild", "running")
	if err := h.b.acp.subagent(t.Context(), childNotification("thr", "thr:subagent:grandchild", "running", "")); err == nil {
		t.Fatal("accepted changed parent")
	}
	if err := h.b.acp.subagent(t.Context(), childNotification("thr", "thr:subagent:child", "new-unknown-state", "")); err == nil {
		t.Fatal("accepted unknown lifecycle")
	}
	for _, tc := range []struct {
		stop string
		want db.SessionStatus
	}{{"error", db.StatusError}, {"cancelled", db.StatusInterrupted}, {"end_turn", db.StatusDone}} {
		if err := h.b.acp.subagent(t.Context(), childNotification("thr", "thr:subagent:child", "idle", tc.stop)); err != nil {
			t.Fatal(err)
		}
		assertChild(t, h, "child", "thr", tc.want)
	}
	// A stale transport retirement must not settle a new writer's observations.
	notify("thr", "thr:subagent:child", "running")
	h.b.acp.retireChildren(0)
	assertChild(t, h, "child", "thr", db.StatusBusy)
}

func TestACPSubagentReaderAndPublishFailures(t *testing.T) {
	for _, stage := range []string{"read", "metadata"} {
		t.Run(stage, func(t *testing.T) {
			h, _, _ := subagentHarness(t)
			update := childNotification("thr", "thr:subagent:child", "idle", "end_turn")
			if stage == "read" {
				h.fake().Handle(codexappserver.MethodThreadRead, func(json.RawMessage) (any, error) { return nil, errors.New("history unavailable") })
			} else {
				oversized := strings.Repeat("x", providerprotocol.MaxEventBytes)
				update.Update.Title = &oversized
			}
			err := h.b.acp.subagent(t.Context(), update)
			if err == nil {
				t.Fatal("failure reported as a recorded child lifecycle")
			}
		})
	}
}

func TestACPSubagentCannotBeResumedAfterReconnect(t *testing.T) {
	h, _, _ := subagentHarness(t)
	// No runtime child map exists here. Native metadata must still prevent
	// adopting a historical child as an independently executable root.
	if err := h.b.acp.resume(t.Context(), h.b.acp.client, "child"); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatal(err)
	}
	for _, call := range h.fake().Calls() {
		if call.Method == "thread/resume" {
			t.Fatal("native reader resumed a child")
		}
	}
}

func TestACPUnannouncedChildInteractionCancels(t *testing.T) {
	h, _, _ := subagentHarness(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, active := h.b.acp.interactionSession(ctx, "thr:subagent:unannounced"); active {
		t.Fatal("unproved child became actionable")
	}
}
