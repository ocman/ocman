package claudeprovider

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/db"
)

func TestBackgroundTaskSpoolFailureFailsTurn(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	h := startLive(t, writeFixture(t, fmt.Sprintf(`{"direction":"stdin","message":{"type":"user"}}
{"direction":"wait","message":%q}
{"direction":"stdout","message":{"type":"system","subtype":"task_started","task_type":"local_agent","task_id":"one"}}
{"direction":"stdin","message":{"type":"user"}}
`, gate)), nil)
	id := h.create(t)
	h.send(t, id, "hi")
	waitFor(t, "child running", func() bool { return h.procs() == 1 })
	h.spoolDown(t, id)
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "child stopped", func() bool { return h.procs() == 0 })
	if life, err := h.adapter.SessionLifecycle(t.Context(), id); err != nil || life.Status != db.StatusError {
		t.Fatalf("lifecycle = %+v %v, want error", life, err)
	}
}
