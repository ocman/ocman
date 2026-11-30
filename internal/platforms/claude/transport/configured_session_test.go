package claudecode

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

func TestConfiguredClaudeSessionPersistsPermissions(t *testing.T) {
	ctx := t.Context()
	env := newRecoveryEnv(t)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(env.data, "config"))
	p, cancel := env.start(t, "")
	defer p.Close()
	defer cancel()
	store, err := sessioncatalog.New(statetest.Open(t, sessioncatalog.Schema))
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := owned.New(ctx, p, store, statev2test.Open(t), "owner")
	if err != nil {
		t.Fatal(err)
	}
	rules := []platforms.PermissionRule{{Permission: "*", Pattern: "*", Action: "deny"}}
	created, err := adapter.CreateSession(ctx, platforms.CreateSessionRequest{
		Directory: env.repo,
		Creation: &platforms.CreationIdentity{
			Origin: "plugin", OriginID: "test-review", Archived: true,
			Configured: true, PermissionRules: rules,
		},
	})
	if err != nil {
		t.Fatalf("create configured Claude session: %v", err)
	}
	if err := adapter.CommitCreation(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := adapter.PermissionRules(ctx, created.ID); !reflect.DeepEqual(got, rules) || err != nil {
		t.Fatalf("published rules = %+v, %v; want %+v", got, err, rules)
	}
}
