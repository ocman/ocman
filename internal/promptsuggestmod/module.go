// Package promptsuggestmod owns the suggested-prompts setting: state.db holds
// it, and internal/promptsuggest carries it to provider supervisors.
package promptsuggestmod

import (
	"context"
	"strconv"
	"sync"

	log "github.com/sirupsen/logrus"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/promptsuggest"
)

type Store interface {
	GetSetting(ctx context.Context, key string) (string, bool, error)
	SetSetting(ctx context.Context, key, value string) error
}

type Deps struct {
	Store Store // nil answers 503
	// Publish hands the setting to provider supervisors.
	Publish func(enabled bool) error
}

type Module struct {
	d Deps
	// mu keeps the saved and published values in step, and hides a save that
	// can still be taken back.
	mu sync.Mutex
}

func NewModule(d Deps) *Module { return &Module{d: d} }

func (*Module) Name() string { return "prompt-suggestions" }

type view struct {
	Enabled bool `json:"enabled"`
}

func (m *Module) Routes(r module.Router) {
	httpx.SettingRoute[view]{
		Name: "suggested prompts", Available: func() bool { return m.d.Store != nil },
		Get: func(ctx context.Context) (any, error) {
			// Wait for a running save: it can still be taken back.
			m.mu.Lock()
			defer m.mu.Unlock()
			enabled, err := m.saved(ctx)
			return view{Enabled: enabled}, err
		},
		Set: func(ctx context.Context, v view) error { return m.set(ctx, v.Enabled) },
	}.Mount(r.Setting, "/api/settings/prompt-suggestions")
}

// Start republishes the saved setting, so one edited in the config file, a
// deleted copy or a save cut short by a crash reaches the supervisors. A
// failure is not worth refusing to start.
func (m *Module) Start(ctx context.Context) error {
	if m.d.Store == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	enabled, err := m.saved(ctx)
	if err == nil {
		err = m.d.Publish(enabled)
	}
	if err != nil {
		log.WithError(err).Error("publishing the suggested prompts setting to supervisors")
	}
	return nil
}

func (m *Module) saved(ctx context.Context) (bool, error) {
	value, _, err := m.d.Store.GetSetting(ctx, promptsuggest.SettingKey)
	return value == "true", err
}

// set never lets supervisors read an opt-in that is not saved: on is saved
// first, off is published first. When the second step fails the first is
// taken back.
func (m *Module) set(ctx context.Context, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	previous, err := m.saved(ctx)
	if err != nil {
		return err
	}
	save := func(ctx context.Context, v bool) error {
		return m.d.Store.SetSetting(ctx, promptsuggest.SettingKey, strconv.FormatBool(v))
	}
	publish := func(_ context.Context, v bool) error { return m.d.Publish(v) }
	first, second := save, publish
	if !enabled {
		first, second = publish, save
	}
	if err := first(ctx, enabled); err != nil {
		return err
	}
	if err := second(ctx, enabled); err != nil {
		if undo := first(context.WithoutCancel(ctx), previous); undo != nil {
			log.WithError(undo).Error("restoring the suggested prompts setting after a failed save")
		}
		return err
	}
	return nil
}
