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
	adapters := g.registry().Platforms()
	jobs := make(chan platforms.Platform, len(adapters))
	for _, p := range adapters {
		if owner, _ := platforms.SplitPlatformID(string(p.ID())); owner != "" && CanonicalSessionIDs(p) {
			jobs <- p
		}
	}
	count := len(jobs)
	close(jobs)
	type result struct {
		platform platforms.Platform
		identity *platforms.SessionIdentity
		err      error
	}
	// Each job publishes at most once, so workers never wait on a caller
	// that has already found the owner or hit the deadline.
	results := make(chan result, count)
	const maxParallelProbes = 8
	for range min(count, maxParallelProbes) {
		go func() {
			for p := range jobs {
				if probe.Err() != nil {
					return
				}
				if !p.Available(probe) {
					results <- result{err: platforms.ErrNotFound}
					continue
				}
				info, err := g.readRemoteIdentity(probe, p, req)
				results <- result{p, info, err}
			}
		}()
	}
	var firstErr error
	for range count {
		select {
		case <-probe.Done():
			return nil, platforms.ErrPlatformUnreachable
		case answer := <-results:
			if probe.Err() != nil {
				return nil, platforms.ErrPlatformUnreachable
			}
			if answer.err == nil {
				cancel()
				return g.mirrorRemoteIdentity(ctx, answer.platform, answer.identity)
			}
			if !errors.Is(answer.err, platforms.ErrNotFound) && (firstErr == nil || errors.Is(answer.err, sessioncatalog.ErrBindingConflict)) {
				firstErr = answer.err
			}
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
