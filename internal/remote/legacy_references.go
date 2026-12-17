package remote

import (
	"context"
	"fmt"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
)

// CanonicalSessionIDs is unconditional: the hub only connects to owners
// speaking the current protocol, which addresses sessions by Ocman ID.
func (*remotePlatform) CanonicalSessionIDs() bool { return true }

func (p *remotePlatform) canonicalIdentity(info platforms.SessionIdentity) bool {
	return info.OwnerID == p.conn.RemoteID() && info.Platform == string(p.NativeKind()) && sessioncatalog.IsID(info.ID) &&
		(info.ParentID == "" || sessioncatalog.IsID(info.ParentID)) && info.NativeID == "" && info.NativeParentID == "" && info.SourceKey != "" && info.CreationState == "ready"
}

type legacyReferenceRequest struct {
	References []string `json:"references"`
}

func (p *remotePlatform) ResolveLegacyReferences(ctx context.Context, refs []string) (map[string]platforms.SessionIdentity, error) {
	payload, err := p.call(ctx, "SessionIdentities", "", legacyReferenceRequest{References: refs})
	if err != nil {
		return nil, identityClientError(err)
	}
	var rows map[string]platforms.SessionIdentity
	if err := unmarshalJSON(payload, &rows); err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	seen := map[string]bool{}
	for _, ref := range refs {
		wanted[ref] = true
	}
	for ref, row := range rows {
		if !wanted[ref] || !p.canonicalIdentity(row) || seen[row.ID] {
			return nil, fmt.Errorf("%w: remote legacy-reference identity mismatch", platforms.ErrPlatformUnreachable)
		}
		seen[row.ID] = true
	}
	return rows, nil
}
