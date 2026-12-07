package claudeprovider

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

func TestStopIndividualBackgroundTask(t *testing.T) {
	l := &live{procs: map[string]*proc{}}
	p := &proc{busy: true, tasks: map[string]bool{"one": true, "two": true}, controls: map[string]chan controlResult{}, done: make(chan struct{})}
	l.procs["s1"] = p
	writes := 0
	p.stdin = sdkWriter{func(b []byte) (int, error) {
		writes++
		var req struct {
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype string `json:"subtype"`
				TaskID  string `json:"task_id"`
			} `json:"request"`
		}
		if err := json.Unmarshal(b, &req); err != nil {
			t.Fatal(err)
		}
		if req.Request.Subtype != "stop_task" || req.Request.TaskID != "one" {
			t.Fatalf("wrong control: %s", b)
		}
		response, _ := json.Marshal(map[string]any{"response": map[string]any{"request_id": req.RequestID, "subtype": "success"}})
		l.receiveControl(p, response)
		return len(b), nil
	}}
	request := func(session, task string) error {
		return l.abortRequest(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"TaskID":"`+task+`"}`)), session)
	}
	if err := request("s1", "one"); err != nil {
		t.Fatal(err)
	}
	if writes != 1 || !p.busy || len(p.tasks) != 2 {
		t.Fatal("stop must await authoritative task events, not end the turn")
	}
	for _, session := range []string{"s1", "other"} {
		if err := request(session, "missing"); !errors.Is(err, platforms.ErrNotFound) {
			t.Fatal(err)
		}
	}
	p.busy = false
	if err := request("s1", "one"); err != nil {
		t.Fatal(err)
	}
	if writes != 2 || p.busy {
		t.Fatal("idle session must retain task stop controls without becoming busy")
	}
}
