package remote

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
)

type nativeWorkFake struct {
	*fakePlatform
	work    []platforms.NativeWork
	stopped []string
	stopErr error
}

func (f *nativeWorkFake) NativeWork(context.Context, string) ([]platforms.NativeWork, error) {
	return f.work, nil
}

func (f *nativeWorkFake) StopNativeWork(_ context.Context, id string, ids []string) error {
	f.stopped = append(append(f.stopped, id), ids...)
	return f.stopErr
}

// Native work crosses the owner boundary so the hub can stop it before a
// platform switch. An owner without a controller has none; an owner without
// the RPC cannot report, which the hub must treat as an error.
func TestRemoteNativeWork(t *testing.T) {
	want := []platforms.NativeWork{{ID: "w1", Kind: "schedule", Description: "nightly report", When: "02:00"}}
	fake := &nativeWorkFake{fakePlatform: &fakePlatform{id: "opencode"}, work: want}
	rp := nativeQueuePair(t, fake)
	got, err := rp.NativeWork(t.Context(), "s1")
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("NativeWork = %+v, %v", got, err)
	}
	if err := rp.StopNativeWork(t.Context(), "s1", []string{"w1"}); err != nil || !reflect.DeepEqual(fake.stopped, []string{"s1", "w1"}) {
		t.Fatalf("StopNativeWork: %v %v", fake.stopped, err)
	}
	fake.stopErr = platforms.ErrPlatformUnreachable
	if err := rp.StopNativeWork(t.Context(), "s1", []string{"w1"}); !errors.Is(err, platforms.ErrPlatformUnreachable) {
		t.Fatalf("stop error lost: %v", err)
	}

	plain := nativeQueuePair(t, &fakePlatform{id: "opencode"})
	if got, err := plain.NativeWork(t.Context(), "s1"); err != nil || len(got) != 0 {
		t.Fatalf("platform without controller: %v %v", got, err)
	}
	if err := plain.StopNativeWork(t.Context(), "s1", nil); err != nil {
		t.Fatalf("stopping nothing: %v", err)
	}
	if err := plain.StopNativeWork(t.Context(), "s1", []string{"w1"}); !errors.Is(err, platforms.ErrUnsupported) {
		t.Fatalf("stopping unknown work: %v", err)
	}

	plain.conn = &RemoteConn{client: unimplementedClient{plain.conn.Client(), "NativeWork"}}
	if _, err := plain.NativeWork(t.Context(), "s1"); err == nil {
		t.Fatal("old owner reported no native work")
	}
}
