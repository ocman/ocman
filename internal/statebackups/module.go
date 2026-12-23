// Package statebackups removes old automatic pre-migration backups of state.db.
package statebackups

import (
	"context"
	"time"

	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

// Module is a joined worker without routes. The server starts modules only
// after every state.db migration, including the session identity cutover, has
// succeeded, so the backups it removes no longer protect a pending one.
type Module struct {
	store           *state.DB
	delay, interval time.Duration
}

var _ module.Runner = (*Module)(nil)

// New delays the first pass so checking a large backup does not compete with
// startup.
func New(store *state.DB) *Module {
	return &Module{store: store, delay: time.Minute, interval: 24 * time.Hour}
}

func (*Module) Name() string         { return "state-backup-retention" }
func (*Module) Routes(module.Router) {}

func (m *Module) Run(ctx context.Context) {
	if m.store == nil {
		return
	}
	select {
	case <-ctx.Done():
		return
	case <-time.After(m.delay):
	}
	module.Every(ctx, m.Name(), m.interval, func(ctx context.Context) {
		if err := m.store.RotateBackups(ctx); err != nil && ctx.Err() == nil {
			module.ReportError(ctx, err)
			log.WithError(err).Warn("state backup rotation incomplete")
		}
	})
}
