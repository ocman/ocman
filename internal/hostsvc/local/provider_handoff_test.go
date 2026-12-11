package local

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/state"
)

// cancelOnUpsert cancels the caller between launch and registration, as a
// departing viewer or dashboard shutdown would.
type cancelOnUpsert struct {
	ProviderState
	cancel context.CancelFunc
	err    error
}

func (s *cancelOnUpsert) UpsertManagedProvider(ctx context.Context, provider, root string, inst state.ManagedInstance) error {
	s.cancel()
	if s.err != nil {
		return s.err
	}
	return s.ProviderState.UpsertManagedProvider(ctx, provider, root, inst)
}

func launchedSupervisors(t *testing.T, m *ProviderManager, dir string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.pid"))
	if err != nil {
		t.Fatal(err)
	}
	var alive []string
	for _, path := range paths {
		id := strings.TrimSuffix(filepath.Base(path), ".pid")
		if ok, err := m.Runtime.Alive(t.Context(), &ocruntime.Instance{ID: id, Kind: ocruntime.KindProviderTmux}); err == nil && ok {
			alive = append(alive, id)
		}
	}
	return alive
}

func TestLaunchRegistrationSurvivesCallerCancellation(t *testing.T) {
	m, root, dir := providerManager(t)
	durable := m.State
	ctx, cancel := context.WithCancel(t.Context())
	m.State = &cancelOnUpsert{ProviderState: durable, cancel: cancel}
	if _, err := m.ensureRoot(ctx, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ensure: %v", err)
	}
	row, ok, err := durable.GetManagedProvider(t.Context(), "fake", root)
	if err != nil || !ok {
		t.Fatalf("launched supervisor not registered: %+v %v %v", row, ok, err)
	}
	m.State = durable
	// Until the registered supervisor finishes starting, an ensure reports it
	// unreachable rather than launching another one.
	var again *hostsvc.EnsureRuntimeResult
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if again, err = m.ensureRoot(t.Context(), root); err == nil || time.Now().After(deadline) {
			break
		}
	}
	if err != nil || again.Launched || again.Endpoint != row.Endpoint {
		t.Fatalf("next ensure did not reuse the registered supervisor: %+v %v", again, err)
	}
	if alive := launchedSupervisors(t, m, dir); len(alive) != 1 {
		t.Fatalf("supervisors = %v, want the registered one only", alive)
	}
}

func TestFailedRegistrationStopsTheSupervisorAfterCancellation(t *testing.T) {
	m, root, dir := providerManager(t)
	durable := m.State
	ctx, cancel := context.WithCancel(t.Context())
	m.State = &cancelOnUpsert{ProviderState: durable, cancel: cancel, err: errors.New("state unavailable")}
	if _, err := m.ensureRoot(ctx, root); err == nil {
		t.Fatal("unregistered supervisor reported as ready")
	}
	if alive := launchedSupervisors(t, m, dir); len(alive) != 0 {
		t.Fatalf("unregistered supervisors still running: %v", alive)
	}
	m.State = durable
	if result, err := m.ensureRoot(t.Context(), root); err != nil || !result.Launched {
		t.Fatalf("next ensure: %+v %v", result, err)
	}
}
