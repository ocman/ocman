package state

import (
	"context"
	"errors"
	"strings"
	"testing"

	plugins "github.com/ocman/ocman/sdk/protocol"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func TestPluginActionAuthorization(t *testing.T) {
	d, desc, _ := pluginFixture(t)
	called := false
	use := func(p plugins.Description, grants []string) error {
		called = true
		if p.ID != desc.ID {
			t.Fatal("wrong identity")
		}
		if len(grants) != 0 {
			return &plugins.WireError{Category: plugins.ErrorPermissionDenied}
		}
		return nil
	}
	for _, id := range []string{desc.ID, "org.example.missing"} {
		if err := d.WithPluginAuthorization(t.Context(), id, use); !errors.Is(err, plugins.ErrUnavailable) {
			t.Fatal(err)
		}
	}
	if called {
		t.Fatal("unauthorized callback")
	}
	requirePluginOK(t, d.SetPluginEnabled(t.Context(), desc.ID, true, []string{"context.owner"}))
	if err := d.WithPluginAuthorization(t.Context(), desc.ID, use); err == nil {
		t.Fatal("lost callback error")
	}
	requirePluginOK(t, d.SetPluginGrants(t.Context(), desc.ID, nil))
	requirePluginOK(t, d.WithPluginAuthorization(t.Context(), desc.ID, use))
	oldHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(oldHooks) })
	hook := logtest.NewGlobal()
	for _, column := range []string{"description_json", "grants_json", "config_json"} {
		t.Run(column, func(t *testing.T) {
			hook.Reset()
			var original string
			requirePluginOK(t, d.db.QueryRow("SELECT "+column+" FROM plugin_registration WHERE id=?", desc.ID).Scan(&original))
			update := "UPDATE plugin_registration SET " + column + "=? WHERE id=?"
			t.Cleanup(func() {
				_, err := d.db.Exec(update, original, desc.ID)
				requirePluginOK(t, err)
			})
			const privateValue = "private invalid authorization value"
			_, err := d.db.Exec(update, privateValue, desc.ID)
			requirePluginOK(t, err)
			if err := d.WithPluginAuthorization(t.Context(), desc.ID, use); !errors.Is(err, ErrPluginState) {
				t.Fatal(err)
			}
			entries := hook.AllEntries()
			if len(entries) != 1 || entries[0].Data["plugin_id"] != desc.ID || entries[0].Data[log.ErrorKey] != "invalid "+column {
				t.Fatalf("missing diagnostic for %s: %v", column, entries)
			}
			line, err := entries[0].String()
			requirePluginOK(t, err)
			if strings.Contains(line, privateValue) {
				t.Fatal("diagnostic exposed the stored value")
			}
		})
	}

	t.Run("cancelled", func(t *testing.T) {
		hook.Reset()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := d.WithPluginAuthorization(ctx, desc.ID, use); !errors.Is(err, context.Canceled) {
			t.Fatalf("authorization error = %v, want cancellation", err)
		}
		if entries := hook.AllEntries(); len(entries) != 0 {
			t.Fatalf("cancellation logged unexpectedly: %v", entries)
		}
	})

	hook.Reset()
	requirePluginOK(t, d.Close())
	if err := d.WithPluginAuthorization(t.Context(), desc.ID, use); !errors.Is(err, ErrPluginState) {
		t.Fatal(err)
	}
	entries := hook.AllEntries()
	if len(entries) != 1 || entries[0].Data["plugin_id"] != desc.ID || entries[0].Data[log.ErrorKey] == nil {
		t.Fatalf("missing database read diagnostic: %v", entries)
	}
}
