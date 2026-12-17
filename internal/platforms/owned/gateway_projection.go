package owned

import (
	"context"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/identity"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

// LookupReference resolves an Ocman session ID. Native IDs are references
// stored on an Ocman session, never addresses; only legacy migration may
// translate one, through ResolveLegacyReferences.
func (g *IdentityGateway) LookupReference(ctx context.Context, scope, reference string) (*platforms.SessionIdentity, error) {
	if identity.IsPendingReference(reference) {
		return nil, platforms.ErrPlatformUnreachable
	}
	if !sessioncatalog.IsID(reference) {
		return nil, g.invalid("invalid Ocman session ID")
	}
	return g.Lookup(ctx, scope, platforms.SessionIdentityRequest{ID: reference})
}

// lookupLegacyReference translates a stored pre-cutover reference, which may
// still be a native ID, during legacy migration only.
func (g *IdentityGateway) lookupLegacyReference(ctx context.Context, scope, reference string) (*platforms.SessionIdentity, error) {
	if identity.IsPendingReference(reference) {
		return nil, platforms.ErrPlatformUnreachable
	}
	if sessioncatalog.IsID(reference) {
		return g.Lookup(ctx, scope, platforms.SessionIdentityRequest{ID: reference})
	}
	return g.Lookup(ctx, scope, platforms.SessionIdentityRequest{NativeID: reference})
}
