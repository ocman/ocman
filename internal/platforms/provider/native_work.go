package provider

import (
	"context"
	"fmt"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/providerprotocol"
)

// NativeWork lists the supervisor's platform-run work for a session. A
// supervisor without the nativeWork capability cannot account for that work,
// so the call fails rather than reporting none.
func (a *Adapter) NativeWork(ctx context.Context, id string) ([]platforms.NativeWork, error) {
	if err := a.nativeWorkSupported(); err != nil {
		return nil, err
	}
	var work []platforms.NativeWork
	if err := a.call(ctx, true, "GET", sessionPath(id, "/native-work"), nil, &work); err != nil {
		return nil, err
	}
	if work == nil {
		work = []platforms.NativeWork{}
	}
	return work, nil
}

// StopNativeWork returns nil only once the supervisor reports that the named
// work no longer runs.
func (a *Adapter) StopNativeWork(ctx context.Context, id string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := a.nativeWorkSupported(); err != nil {
		return err
	}
	return a.call(ctx, true, "POST", sessionPath(id, "/native-work"), providerprotocol.StopNativeWorkRequest{IDs: ids}, nil)
}

func (a *Adapter) nativeWorkSupported() error {
	if a.draining || !a.hello.Capabilities.NativeWork {
		return fmt.Errorf("%s supervisor cannot report its native work until it is replaced: %w", a.hello.PlatformID, platforms.ErrUnsupported)
	}
	return nil
}
