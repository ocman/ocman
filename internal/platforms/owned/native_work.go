package owned

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
)

var _ platforms.NativeWorkController = (*Adapter)(nil)

// NativeWork lists the native provider's own work for an Ocman session. A
// provider without a controller runs none.
func (a *Adapter) NativeWork(ctx context.Context, id string) ([]platforms.NativeWork, error) {
	nativeID, err := a.nativeID(ctx, id)
	if err != nil {
		return nil, err
	}
	controller, ok := a.native.(platforms.NativeWorkController)
	if !ok {
		return nil, nil
	}
	return controller.NativeWork(ctx, nativeID)
}

// StopNativeWork stops native work listed by NativeWork.
func (a *Adapter) StopNativeWork(ctx context.Context, id string, ids []string) error {
	nativeID, err := a.nativeID(ctx, id)
	if err != nil {
		return err
	}
	controller, ok := a.native.(platforms.NativeWorkController)
	if !ok {
		if len(ids) == 0 {
			return nil
		}
		return platforms.ErrUnsupported
	}
	return controller.StopNativeWork(ctx, nativeID, ids)
}
