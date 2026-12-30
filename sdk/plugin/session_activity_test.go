package plugin_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ocman/ocman/sdk/plugin"
)

func TestActivitySessionHandler(t *testing.T) {
	var got []string
	var fail error
	h := plugin.ActivitySessionHandler(
		func(_ context.Context, _ string, c plugin.SessionCompleted) error {
			got = append(got, "completed "+c.Text)
			return nil
		},
		func(_ context.Context, p plugin.SessionPartial) error {
			got = append(got, "partial "+p.Text)
			return nil
		},
		func(_ context.Context, a plugin.SessionActivity) error {
			got = append(got, "activity "+a.Tool+" "+a.State)
			return fail
		})
	call := func(h plugin.Handler, method string, version plugin.Version, params any) error {
		raw, _ := json.Marshal(params)
		_, err := h(t.Context(), plugin.Call{OperationID: "op", Capability: "session", Version: version, Method: method, Params: raw}, nil)
		return err
	}
	latest := plugin.ActivitySessionCapability.Version
	activity := plugin.SessionActivity{SessionID: "s", TurnID: "t", ActivityID: "a", Tool: "bash", State: plugin.SessionActivityDone}
	for method, params := range map[string]any{
		plugin.SessionActivityMethod:  activity,
		plugin.SessionPartialMethod:   plugin.SessionPartial{SessionID: "s", TurnID: "t", Text: "Hi"},
		plugin.SessionCompletedMethod: plugin.SessionCompleted{SessionID: "s", Text: "Hi"},
	} {
		got = nil
		if err := call(h, method, latest, params); err != nil || len(got) != 1 {
			t.Errorf("%s: %v %v", method, got, err)
		}
	}
	got = nil
	for name, err := range map[string]error{
		"older version": call(h, plugin.SessionActivityMethod, plugin.ReasoningSessionCapability.Version, activity),
		"invalid":       call(h, plugin.SessionActivityMethod, latest, plugin.SessionActivity{}),
		"no handler":    call(plugin.ActivitySessionHandler(nil, nil, nil), plugin.SessionActivityMethod, latest, activity),
	} {
		if err == nil || len(got) != 0 {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	fail = errors.New("busy")
	if err := call(h, plugin.SessionActivityMethod, latest, activity); !errors.Is(err, fail) {
		t.Errorf("handler error: %v", err)
	}
}
