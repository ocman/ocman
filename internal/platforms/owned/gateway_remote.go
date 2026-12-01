package owned

import (
	"context"
	"errors"
	"time"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

// An unscoped canonical link may arrive before the first remote inventory.
// Probe only connected adapters, with one shared deadline, and never fall
// back to another owner when the caller supplied an explicit scope.
func (g *IdentityGateway) lookupColdRemote(ctx context.Context, req platforms.SessionIdentityRequest) (*platforms.SessionIdentity, error) {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var firstErr error
	for _, p := range g.registry().Platforms() {
		if probe.Err() != nil {
			return nil, platforms.ErrPlatformUnreachable
		}
		if owner, _ := platforms.SplitPlatformID(string(p.ID())); owner == "" || !CanonicalSessionIDs(p) || !p.Available(probe) {
			continue
		}
		info, err := g.readRemoteIdentity(probe, p, req)
		if err == nil {
			return g.mirrorRemoteIdentity(ctx, p, info)
		}
		if errors.Is(err, sessioncatalog.ErrBindingConflict) {
			return nil, err
		}
		if !errors.Is(err, platforms.ErrNotFound) && firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, platforms.ErrNotFound
}

func (g *IdentityGateway) readRemoteIdentity(ctx context.Context, p platforms.Platform, req platforms.SessionIdentityRequest) (*platforms.SessionIdentity, error) {
	remote, _ := platforms.SplitPlatformID(string(p.ID()))
	resolver, ok := p.(platforms.SessionIdentityResolver)
	if !ok {
		return nil, platforms.ErrUnsupported
	}
	info, err := resolver.SessionIdentity(ctx, req)
	if err != nil {
		return nil, err
	}
	if info == nil || info.OwnerID != resolver.SessionOwnerID() || info.OwnerID != remote || info.Platform != nativePlatformKind(p) || info.OwnerID == g.owner || (req.ID != "" && info.ID != req.ID) || info.NativeID != "" || info.NativeParentID != "" {
		return nil, sessioncatalog.ErrBindingConflict
	}
	return info, nil
}

func (g *IdentityGateway) mirrorRemoteIdentity(ctx context.Context, p platforms.Platform, info *platforms.SessionIdentity) (*platforms.SessionIdentity, error) {
	if err := g.store.MirrorCanonical(ctx, identityRecord(info)); err != nil {
		return nil, err
	}
	copy := *info
	copy.Platform = string(p.ID())
	return &copy, nil
}
