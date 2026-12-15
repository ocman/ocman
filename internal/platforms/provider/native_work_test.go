package provider

import (
	"context"
	"errors"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// A supervisor that cannot report its native work must not read as having none.
func TestNativeWorkCapabilityFailsClosed(t *testing.T) {
	for name, a := range map[string]*Adapter{
		"without capability": {},
		"draining":           {draining: true, hello: providerprotocol.Hello{Capabilities: providerprotocol.Capabilities{NativeWork: true}}},
	} {
		t.Run(name, func(t *testing.T) {
			if work, err := a.NativeWork(context.Background(), "s"); !errors.Is(err, platforms.ErrUnsupported) || work != nil {
				t.Fatalf("list = %v %v", work, err)
			}
			if err := a.StopNativeWork(context.Background(), "s", []string{"w"}); !errors.Is(err, platforms.ErrUnsupported) {
				t.Fatalf("stop = %v", err)
			}
			if err := a.StopNativeWork(context.Background(), "s", nil); err != nil {
				t.Fatalf("stopping nothing = %v", err)
			}
		})
	}
}
