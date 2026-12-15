package owned

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

type nativeWorkPlatform struct {
	*nativePlatform
	listed  []string
	stopped map[string][]string
}

func (p *nativeWorkPlatform) NativeWork(_ context.Context, id string) ([]platforms.NativeWork, error) {
	p.listed = append(p.listed, id)
	return []platforms.NativeWork{{ID: "loop-1", Kind: "loop", Description: "check CI", When: "every 5m"}}, nil
}

func (p *nativeWorkPlatform) StopNativeWork(_ context.Context, id string, ids []string) error {
	p.stopped[id] = ids
	return nil
}

// The registered adapter forwards native work with native IDs only crossing
// into the provider, so hub calls reach the platform that runs the work.
func TestNativeWorkForwardsThroughCanonicalAdapter(t *testing.T) {
	a, native, _ := fixture(t)
	publish(t, a, native.rows...)
	rows, err := a.Sessions(t.Context(), "", 0)
	if err != nil {
		t.Fatal(err)
	}
	id := rows[0].ID
	var controller platforms.NativeWorkController = a
	// Without a native controller there is no native work.
	if work, err := controller.NativeWork(t.Context(), id); err != nil || len(work) != 0 {
		t.Fatalf("work without controller: %v %v", work, err)
	}
	if err := controller.StopNativeWork(t.Context(), id, nil); err != nil {
		t.Fatalf("stopping nothing: %v", err)
	}
	if err := controller.StopNativeWork(t.Context(), id, []string{"x"}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("stopping unknown work: %v", err)
	}
	p := &nativeWorkPlatform{nativePlatform: native, stopped: map[string][]string{}}
	a.native = p
	work, err := controller.NativeWork(t.Context(), id)
	if err != nil || len(work) != 1 || work[0].ID != "loop-1" || !slices.Equal(p.listed, []string{"native"}) {
		t.Fatalf("listed %v %v via %v", work, err, p.listed)
	}
	if err := controller.StopNativeWork(t.Context(), id, []string{"loop-1"}); err != nil || !slices.Equal(p.stopped["native"], []string{"loop-1"}) {
		t.Fatalf("stopped %v %v", p.stopped, err)
	}
	if _, err := controller.NativeWork(t.Context(), "ocm_00000000-0000-4000-8000-00000000000f"); err == nil {
		t.Fatal("unknown session listed")
	}
}
