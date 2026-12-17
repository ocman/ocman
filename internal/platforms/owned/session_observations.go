package owned

import (
	"context"

	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/statev2"
)

// observationTarget resolves a provider observation to the Ocman session it is
// stored under. An error ends the provider stream before its cursor advances,
// so an observation for a session still being created is replayed, not lost.
func (a *Adapter) observationTarget(ctx context.Context, nativeID string) (statev2.Instance, sessioncatalog.Session, bool, error) {
	row, err := a.historyIdentity(ctx, nativeID)
	if err != nil {
		return statev2.Instance{}, row, false, err
	}
	if row.Purged {
		return statev2.Instance{}, row, false, nil
	}
	instance, err := a.history.FindInstance(ctx, a.owner, a.source.Platform, a.source.SourceKey)
	return instance, row, err == nil, err
}

// rekeySessionObservations maps observations stored before v35 under native
// IDs to their Ocman sessions, for every retained source of this platform.
func rekeySessionObservations(ctx context.Context, history *statev2.DB, catalogue *sessioncatalog.Store, owner, platform string) error {
	instances, err := history.Instances(ctx, owner, platform)
	if err != nil {
		return err
	}
	for _, instance := range instances {
		natives, err := history.UnkeyedSessionObservations(ctx, instance.ID)
		if err != nil || len(natives) == 0 {
			if err != nil {
				return err
			}
			continue
		}
		source := sessioncatalog.Source{OwnerID: owner, Platform: platform, SourceKey: instance.SourceKey}
		identities := map[string]string{}
		for start := 0; start < len(natives); start += 500 {
			batch := natives[start:min(start+500, len(natives))]
			if err := adoptNativeSessions(ctx, catalogue, source, batch, identities); err != nil {
				return err
			}
		}
		if err := history.RekeySessionObservations(ctx, instance.ID, identities); err != nil {
			return err
		}
	}
	return nil
}

// adoptNativeSessions maps native IDs to Ocman IDs, allocating one for every
// native session the catalogue has not bound yet so its history is kept. A
// native ID that may belong to an in-flight create stays unmapped and keeps its
// native key until a later startup.
func adoptNativeSessions(ctx context.Context, catalogue *sessioncatalog.Store, source sessioncatalog.Source, natives []string, identities map[string]string) error {
	rows, err := catalogue.FindBindings(ctx, source, natives)
	if err != nil {
		return err
	}
	var unbound []sessioncatalog.NativeSession
	for _, native := range natives {
		if row, ok := rows[native]; ok {
			identities[native] = row.ID
		} else {
			unbound = append(unbound, sessioncatalog.NativeSession{ID: native})
		}
	}
	if len(unbound) == 0 {
		return nil
	}
	if _, err := catalogue.Reconcile(ctx, source, unbound); err != nil {
		return err
	}
	ids := make([]string, len(unbound))
	for i, row := range unbound {
		ids[i] = row.ID
	}
	if rows, err = catalogue.FindBindings(ctx, source, ids); err != nil {
		return err
	}
	for native, row := range rows {
		if row.CreationState == sessioncatalog.Ready {
			identities[native] = row.ID
		}
	}
	return nil
}
