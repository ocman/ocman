package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platforms"
)

type helperRuntime struct {
	factoryRuntime
	endpoint string
}

func (r *helperRuntime) Launch(ctx context.Context, s ocruntime.LaunchSpec) (*ocruntime.Instance, error) {
	inst, err := r.factoryRuntime.Launch(ctx, s)
	if inst != nil {
		inst.Endpoint = r.endpoint
	}
	return inst, err
}

// The connection sends helpers to its own server and nowhere else.
func TestOpenCodeConnectionRunsHelpersOnItsServer(t *testing.T) {
	isolateMachineHome(t)
	var mu sync.Mutex
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/info" {
			_, _ = w.Write([]byte(`{"version":"2.2.7"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "opencode.db")
	createOpenCodeDB(t, path)
	f, c := machineOpenCode(t, path, &helperRuntime{endpoint: server.URL})
	p, err := f.openCode(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer p.(*openCodeConnection).Close()
	helper, ok := p.(platforms.ToolFreeHelper)
	if !ok {
		t.Fatal("OpenCode connection has no tool-free helper")
	}
	id := platforms.NewHelperID()
	// The fake never confirms the session, so the run must be refused and cleaned.
	if _, err := helper.RunToolFreeHelper(t.Context(), platforms.ToolFreeHelperRequest{ID: id, Directory: t.TempDir()}); err == nil {
		t.Fatal("an unconfirmed helper answered")
	}
	if err := helper.CleanToolFreeHelper(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	seen := strings.Join(calls, "\n")
	if !strings.Contains(seen, "POST /api/session") || strings.Count(seen, "DELETE /api/session/ses_ocmhelper") != 2 {
		t.Fatalf("calls:\n%s", seen)
	}
}
