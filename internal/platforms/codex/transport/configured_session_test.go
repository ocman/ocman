package codextransport

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2/statev2test"
)

func TestConfiguredCodexSessionPersistsPermissionsBeforePublication(t *testing.T) {
	ctx := t.Context()
	p := newRig(t).platform(ctx)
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
		Directory: t.TempDir(),
		Creation: &platforms.CreationIdentity{
			Origin: "plugin", OriginID: "test-review", Archived: true,
			Configured: true, PermissionRules: rules,
		},
	})
	if err != nil {
		t.Fatalf("create configured Codex session: %v", err)
	}
	if got, err := p.PermissionRules(ctx, "thr"); !reflect.DeepEqual(got, rules) || err != nil {
		t.Fatalf("rules before publication = %+v, %v; want %+v", got, err, rules)
	}
	if err := adapter.CommitCreation(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := adapter.PermissionRules(ctx, created.ID); !reflect.DeepEqual(got, rules) || err != nil {
		t.Fatalf("published rules = %+v, %v; want %+v", got, err, rules)
	}
}

func TestCodexDisposeSessionReportsProviderCleanupFailure(t *testing.T) {
	ctx := t.Context()
	p := newRig(t).platform(ctx)
	created, err := p.CreateSession(ctx, platforms.CreateSessionRequest{Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	err = p.DisposeSession(ctx, platforms.DisposeSessionRequest{SessionID: created.ID})
	if err == nil || !strings.Contains(err.Error(), "provider sessions cannot be deleted") {
		t.Fatalf("dispose Codex session = %v; want provider cleanup failure", err)
	}
}
