// Package otelsettings owns the instance preference for OpenTelemetry export.
package otelsettings

import (
	"context"
	"errors"
	"strconv"

	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/telemetry"
)

const exportAllowedKey = "telemetry.export_allowed"

// Allowed preserves existing deployments unless they opt out. A setting that
// cannot be read or parsed must never enable export.
func Allowed(ctx context.Context, db *state.DB) (bool, error) {
	value, ok, err := db.GetSetting(ctx, exportAllowedKey)
	if err != nil || !ok {
		return err == nil, err
	}
	return strconv.ParseBool(value)
}

type Module struct{ Store *state.DB }

func (*Module) Name() string { return "otel-settings" }

func (m *Module) Routes(r module.Router) {
	type update struct {
		Allowed *bool `json:"allowed"`
	}
	type view struct {
		Allowed bool `json:"allowed"`
		Active  bool `json:"active"`
	}
	httpx.SettingRoute[update]{
		Name:      "OpenTelemetry export preference",
		Available: func() bool { return m.Store != nil },
		Get: func(ctx context.Context) (any, error) {
			allowed, err := Allowed(ctx, m.Store)
			return view{Allowed: allowed, Active: telemetry.Enabled()}, err
		},
		Validate: func(v *update) error {
			if v.Allowed == nil {
				return errors.New("allowed is required")
			}
			return nil
		},
		Set: func(ctx context.Context, v update) error {
			return m.Store.SetSetting(ctx, exportAllowedKey, strconv.FormatBool(*v.Allowed))
		},
		Reread: true,
	}.Mount(r.Setting, "/api/settings/otel-export")
}
