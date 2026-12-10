package antigravity

import (
	"context"
	"io"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/provider"
	log "github.com/sirupsen/logrus"
)

// ProxyEvents streams a managed session from its supervisor, attaching or
// relaunching it as a send would. A standalone conversation is read-only:
// its stream stays open without platform events, so the owner's history
// notifications still reach viewers, and it never launches a supervisor.
func (p *Platform) ProxyEvents(ctx context.Context, id string, w io.Writer, flush func()) error {
	managed, err := p.managed(id)
	if err != nil {
		return err
	}
	if !managed {
		<-ctx.Done()
		return ctx.Err()
	}
	a, err := p.eventAdapter(ctx)
	if err != nil {
		return err
	}
	return a.ProxyEvents(ctx, id, w, flush)
}

// eventAdapter re-probes through the serialized ensure, so a stream never
// keeps retrying the socket of a supervisor that exited. While an ensure
// drains the old supervisor, that supervisor still serves events.
func (p *Platform) eventAdapter(ctx context.Context) (*provider.Adapter, error) {
	r := p.runtime
	if r == nil {
		return nil, platforms.ErrPlatformUnreachable
	}
	select {
	case r.ensureSem <- struct{}{}:
	default:
		if a := p.current(); a != nil {
			return a, nil
		}
		if err := r.lockEnsure(ctx); err != nil {
			return nil, err
		}
	}
	defer r.unlockEnsure()
	if !p.RuntimeAvailable() {
		if a := p.current(); a != nil {
			return a, nil
		}
		return nil, platforms.ErrPlatformUnreachable
	}
	_, a, err := r.ensureLocked(ctx)
	return a, err
}

// SessionAccess matches EnrichStoredSessions: only managed sessions accept
// turns, and only while a supervisor is attached or can be launched.
func (p *Platform) SessionAccess(_ context.Context, id string) (platforms.SessionAccess, error) {
	managed, err := p.managed(id)
	if p.noteBindingError(id, err) {
		log.WithError(err).WithField("session_id", id).Warn("reading Antigravity session binding")
	}
	switch {
	case err != nil:
		return platforms.SessionUnavailable, err
	case !managed:
		return platforms.SessionReadOnly, nil
	case p.current() != nil || p.RuntimeAvailable():
		return platforms.SessionWritable, nil
	}
	return platforms.SessionUnavailable, nil
}
