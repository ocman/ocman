package sessionhandoff

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A switch refuses new admissions and waits for those in flight; it gives up
// after the settle window or when its request ends, reopening admission.
func TestSwitchFenceWaitsForAdmissions(t *testing.T) {
	m := &Module{settle: 20 * time.Millisecond}
	const root = "ocm_root"
	release, err := m.Admit(root)
	if err != nil {
		t.Fatal(err)
	}
	other, err := m.Admit(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.beginSwitch(t.Context(), root); err == nil || m.Switching(root) {
		t.Fatalf("switch passed an admitted delivery: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.beginSwitch(ctx, root); !errors.Is(err, context.Canceled) || m.Switching(root) {
		t.Fatalf("cancelled switch: %v", err)
	}
	release()
	release() // idempotent: the other admission still holds the fence
	done := make(chan error, 1)
	m.settle = time.Minute
	go func() {
		end, err := m.beginSwitch(t.Context(), root)
		if err == nil {
			if _, admitErr := m.Admit(root); !errors.Is(admitErr, ErrSwitching) {
				err = errors.New("admitted during a switch")
			}
			end()
		}
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("switch did not wait: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	other()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if release, err := m.Admit(root); err != nil {
		t.Fatalf("admission stayed closed after the switch: %v", err)
	} else {
		release()
	}
}
