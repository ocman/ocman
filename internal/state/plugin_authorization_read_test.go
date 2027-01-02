package state

import (
	"context"
	"errors"
	"testing"
	"time"

	plugins "github.com/ocman/ocman/sdk/protocol"
)

// Plugin reads authorize on every request. They must not queue behind another
// user of the only writer connection, and must still see a revoked grant at once.
func TestPluginAuthorizationDoesNotWaitForWriter(t *testing.T) {
	d, desc, _ := pluginFixture(t)
	requirePluginOK(t, d.SetPluginEnabled(t.Context(), desc.ID, true, []string{"grant"}))
	grants := func() []string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		var got []string
		requirePluginOK(t, d.WithPluginAuthorization(ctx, desc.ID, func(_ plugins.Description, approved []string) error {
			got = approved
			return nil
		}))
		return got
	}
	tx, err := d.db.BeginTx(t.Context(), nil)
	requirePluginOK(t, err)
	got := grants()
	requirePluginOK(t, tx.Rollback())
	if len(got) != 1 || got[0] != "grant" {
		t.Fatalf("grants while a write is open = %q", got)
	}
	for range 100 {
		requirePluginOK(t, d.SetPluginGrants(t.Context(), desc.ID, []string{"grant"}))
		if got := grants(); len(got) != 1 {
			t.Fatalf("grants after approval = %q", got)
		}
		requirePluginOK(t, d.SetPluginGrants(t.Context(), desc.ID, nil))
		if got := grants(); len(got) != 0 {
			t.Fatalf("revoked grants still apply: %q", got)
		}
	}
	requirePluginOK(t, d.SetPluginEnabled(t.Context(), desc.ID, false, nil))
	use := func(plugins.Description, []string) error { t.Error("authorized"); return nil }
	if err := d.WithPluginAuthorization(t.Context(), desc.ID, use); !errors.Is(err, plugins.ErrUnavailable) {
		t.Fatalf("disabled plugin: %v", err)
	}
	requirePluginOK(t, d.read.Close())
	if err := d.WithPluginAuthorization(t.Context(), desc.ID, use); !errors.Is(err, ErrPluginState) {
		t.Fatalf("unreadable state did not fail closed: %v", err)
	}
}
