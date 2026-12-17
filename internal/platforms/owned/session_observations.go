package owned

import (
	"context"
	"errors"

	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/statev2"
	log "github.com/sirupsen/logrus"
)

// observationTarget resolves a provider observation to the key it is stored
// under. A bound session keeps its Ocman ID through creation, so it is used
// whatever the creation state. Before a new session's native ID is attached
// nothing names it yet: the observation is kept under the native ID and moved
// when it is attached (attachObservations). Failing instead would end the
// provider stream and replay it, stalling every session until creation ends.
// published reports whether the session is visible, so changes may notify.
func (a *Adapter) observationTarget(ctx context.Context, nativeID string) (target observationKey, ok bool, err error) {
	if err := a.checkSource(ctx); err != nil {
		return target, false, err
	}
	instance, err := a.history.FindInstance(ctx, a.owner, a.source.Platform, a.source.SourceKey)
	if err != nil {
		return target, false, err
	}
	target.instance = instance.ID
	row, err := a.store.FindBinding(ctx, a.binding(nativeID))
	if errors.Is(err, sessioncatalog.ErrNotFound) {
		row, err = a.historyIdentity(ctx, nativeID)
		if errors.Is(err, sessioncatalog.ErrCreating) {
			target.session = nativeID
			return target, true, nil
		}
	}
	if err != nil {
		return target, false, err
	}
	if row.Purged {
		return target, false, nil
	}
	target.session, target.published = row.ID, !historyHidden(row)
	return target, true, nil
}

type observationKey struct {
	instance, session string
	published         bool
}

// attachObservations moves observations kept under a native ID while its
// session was being created to the session's Ocman ID. A failure is only
// logged: startup re-keys whatever is left.
func (a *Adapter) attachObservations(ctx context.Context, id, nativeID string) {
	if a.history == nil {
		return
	}
	instance, err := a.history.FindInstance(ctx, a.owner, a.source.Platform, a.source.SourceKey)
	if err == nil {
		err = a.history.RekeySessionObservations(ctx, instance.ID, map[string]string{nativeID: id})
	}
	if err != nil && !errors.Is(err, statev2.ErrNotFound) {
		log.WithContext(ctx).WithError(err).WithField("session_id", id).Warn("moving early session observations")
	}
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
// native session the catalogue has not bound yet so its history is kept. An
// already bound native maps to its Ocman ID whatever its creation state, since
// that ID is stable. An unbound native that may belong to an in-flight create
// stays unmapped and keeps its native key until a later startup.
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
