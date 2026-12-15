package antigravity

import "github.com/ocman/ocman/internal/platforms"

var (
	_ platforms.CachedSessionObserver     = (*Platform)(nil)
	_ platforms.CachedSessionAvailability = (*Platform)(nil)
)

func (p *Platform) ObservationLocks() []*platforms.ObservationMutex {
	if a := p.current(); a != nil {
		return a.ObservationLocks()
	}
	return nil
}

// Sidebar reads use the current supervisor's event cache without starting agy.
func (p *Platform) CachedSessionObservations() map[string]platforms.LiveState {
	if a := p.current(); a != nil {
		return a.CachedSessionObservations()
	}
	return nil
}

func (p *Platform) CachedSessionAvailable() bool {
	a := p.current()
	return a != nil && a.CachedSessionAvailable()
}
