package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/antigravity"
	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/server"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/testutil"
)

func TestConnectionFactoryBuildsManagedAntigravity(t *testing.T) {
	core := statetest.Open(t, platformconnections.Schema)
	native := t.TempDir()
	store := platformconnections.New(core).WithAntigravityDirectory(native)
	if _, err := store.Initialize(t.Context(), platformconnections.Seed{}); err != nil {
		t.Fatal(err)
	}
	c, err := store.Create(t.Context(), platformconnections.Input{Kind: "antigravity", Name: "Antigravity", Configuration: "existing", Directory: native, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var got antigravity.Config
	previous := newManagedAntigravity
	t.Cleanup(func() { newManagedAntigravity = previous })
	newManagedAntigravity = func(ctx context.Context, cfg antigravity.Config) (*antigravity.Platform, error) {
		got = cfg
		return previous(ctx, cfg)
	}
	f := connectionFactory{state: core, dataDir: testutil.ShortTempDir(t, "agc-")}
	p, err := f.build(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.(interface{ Close() }).Close)
	if got.Root != native || got.DataDir != f.dataDir || got.State != core || p.ID() != antigravity.ID {
		t.Fatalf("managed Antigravity config = %+v", got)
	}
	if _, ok := p.(platforms.ConnectionInspector); !ok {
		t.Fatal("named Antigravity has no inspector")
	}

	newManagedAntigravity = func(context.Context, antigravity.Config) (*antigravity.Platform, error) {
		return nil, errors.New("boom")
	}
	if p, err := f.build(t.Context(), c); err == nil || p != nil {
		t.Fatalf("failed build returned %v %v", p, err)
	}
}

func TestExplicitAntigravityBuildFailureIsAStartupIssue(t *testing.T) {
	previous := newManagedAntigravity
	t.Cleanup(func() { newManagedAntigravity = previous })
	newManagedAntigravity = func(context.Context, antigravity.Config) (*antigravity.Platform, error) {
		return nil, errors.New("private runtime must not use a symlink")
	}
	core := statetest.Open(t, platformconnections.Schema)
	integrations, issues := explicitIntegrations(t.Context(), map[string]bool{antigravity.ID: true}, nil, core, ocapi.Auth{})
	if len(integrations) != 0 || len(issues) != 1 || issues[0].ID != server.IssueAntigravityUnavailable ||
		!strings.Contains(issues[0].Message, "symlink") || issues[0].Hint == "" {
		t.Fatalf("integrations=%v issues=%+v", integrations, issues)
	}

	newManagedAntigravity = func(context.Context, antigravity.Config) (*antigravity.Platform, error) {
		return antigravity.New(t.TempDir())
	}
	integrations, issues = explicitIntegrations(t.Context(), map[string]bool{antigravity.ID: true, "codex": false}, nil, core, ocapi.Auth{})
	if len(integrations) != 1 || len(issues) != 0 {
		t.Fatalf("integrations=%v issues=%+v", integrations, issues)
	}
}

func TestConnectionLifecycleReportsPrerequisitesWithoutClaimingAnAccount(t *testing.T) {
	core := statetest.Open(t, platformconnections.Schema)
	c := platformconnections.Connection{ID: "cnx_agy", Kind: "antigravity", Configuration: "existing", Directory: t.TempDir()}
	p := &lifecycleNative{Fake: &platformtest.Fake{PlatformID: "antigravity"}, inspection: platforms.ConnectionInspection{
		Message:       "Uses the current agy sign-in.",
		Prerequisites: []platforms.ConnectionPrerequisite{{Label: "Antigravity CLI", OK: true, Detail: "agy 1.5.25"}, {Label: "tmux", Detail: "tmux not found on PATH."}},
	}}
	lifecycle := connectionLifecycle(connectionFactory{state: core}, platformconnections.NewRouter(platformconnections.New(core)), []platforms.ID{platforms.ID(c.ID)}, []platforms.Integration{p})
	result, err := lifecycle.Inspect(t.Context(), c)
	if err != nil || result.Status != "dependencies-missing" || result.Account != "" || result.Instructions != p.inspection.Message {
		t.Fatalf("missing tmux: %+v %v", result, err)
	}
	if len(result.Checks) != 2 || result.Checks[0].Label != "Antigravity CLI" || !result.Checks[0].OK || result.Checks[1].OK {
		t.Fatalf("checks = %+v", result.Checks)
	}
	p.inspection.Ready = true
	p.inspection.Prerequisites[1].OK = true
	result, err = lifecycle.Inspect(t.Context(), c)
	if err != nil || result.Status != "ready" || result.Account != "" || len(result.Checks) != 2 {
		t.Fatalf("ready: %+v %v", result, err)
	}
}

func TestConnectionConfigurationsOfferOnlyTheCurrentAntigravitySignIn(t *testing.T) {
	native := t.TempDir()
	t.Setenv("OCMAN_ANTIGRAVITY_DATA_DIR", native)
	configs := connectionConfigurations()
	config, ok := configs[antigravity.ID]
	if !ok || config.ExistingDirectory != native || config.SeparateConfiguration || config.Label != "Antigravity" {
		t.Fatalf("Antigravity configuration = %+v %v", config, ok)
	}
	store, err := initializeConnections(t.Context(), statetest.Open(t, platformconnections.Schema), false, nil, configs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Reserve(t.Context(), antigravity.ID, "existing", native); err != nil {
		t.Fatalf("startup store rejected the native Antigravity store: %v", err)
	}
	if _, err := store.Reserve(t.Context(), antigravity.ID, "isolated", native); !errors.Is(err, platformconnections.ErrInvalid) {
		t.Fatalf("startup store accepted a separate Antigravity account: %v", err)
	}
}

func TestUnboundEnabledAntigravityIsNotReadyDespitePrerequisites(t *testing.T) {
	previousInspect := inspectAntigravityConfiguration
	t.Cleanup(func() { inspectAntigravityConfiguration = previousInspect })
	inspections := 0
	inspectAntigravityConfiguration = func(context.Context) (platforms.ConnectionInspection, error) {
		inspections++
		return platforms.ConnectionInspection{Ready: true}, nil
	}
	core := statetest.Open(t, platformconnections.Schema)
	native := t.TempDir()
	store := platformconnections.New(core).WithAntigravityDirectory(native)
	if _, err := store.Initialize(t.Context(), platformconnections.Seed{}); err != nil {
		t.Fatal(err)
	}
	c, err := store.Create(t.Context(), platformconnections.Input{Kind: "antigravity", Name: "Antigravity", Configuration: "existing", Directory: native, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	reloadPending := true
	pending := connectionLifecycle(connectionFactory{state: core, reloadPending: func(id string) bool { return id == c.ID && reloadPending }}, platformconnections.NewRouter(store), nil, nil)
	if check, err := pending.Inspect(t.Context(), c); err != nil || check.Status != "starting" {
		t.Fatalf("waiting for composition should be shown as startup, not failure: %+v %v", check, err)
	}
	reloadPending = false
	if check, err := pending.Inspect(t.Context(), c); err != nil || check.Status != "error" {
		t.Fatalf("an unscheduled connection should not show startup progress: %+v %v", check, err)
	}
	previous := newManagedAntigravity
	t.Cleanup(func() { newManagedAntigravity = previous })
	newManagedAntigravity = func(context.Context, antigravity.Config) (*antigravity.Platform, error) {
		return nil, errors.New("private runtime must not use a symlink")
	}
	f := connectionFactory{state: core, dataDir: testutil.ShortTempDir(t, "agc-"), reloadPending: func(id string) bool { return id == c.ID && reloadPending }}
	integrations, keys, err := f.buildCollection(t.Context(), store)
	if err != nil || len(integrations) != 0 {
		t.Fatalf("failed build composed: %v %v", integrations, err)
	}
	lifecycle := connectionLifecycle(f, platformconnections.NewRouter(store), keys, integrations)
	check, err := lifecycle.Inspect(t.Context(), c)
	if err != nil || check.Status != "error" || !strings.Contains(check.Instructions, "symlink") {
		t.Fatalf("failed build qualified as ready: %+v %v", check, err)
	}
	reloadPending = true
	if check, err := lifecycle.Inspect(t.Context(), c); err != nil || check.Status != "starting" {
		t.Fatalf("a scheduled retry should supersede the old failure: %+v %v", check, err)
	}
	if inspections != 0 {
		t.Fatalf("enabled unbound connection ran %d setup inspections", inspections)
	}
	// An unsaved setup inspection still reports prerequisite readiness.
	c.Enabled = false
	if check, err := lifecycle.Inspect(t.Context(), c); err != nil || check.Status != "ready" {
		t.Fatalf("setup inspection: %+v %v", check, err)
	}
	if inspections != 1 {
		t.Fatalf("unsaved setup ran %d inspections, want one", inspections)
	}
}

type refreshingNative struct {
	*platformtest.Fake
	refreshed int
}

func (n *refreshingNative) RefreshModelCatalog() { n.refreshed++ }

func TestConnectionRecheckRefreshesBoundModelCatalog(t *testing.T) {
	core := statetest.Open(t, platformconnections.Schema)
	named := &refreshingNative{Fake: &platformtest.Fake{PlatformID: "antigravity"}}
	migrated := &refreshingNative{Fake: &platformtest.Fake{PlatformID: "antigravity"}}
	plain := &platformtest.Fake{PlatformID: "claudecode"}
	lifecycle := connectionLifecycle(connectionFactory{state: core}, platformconnections.NewRouter(platformconnections.New(core)),
		[]platforms.ID{"cnx_named", "antigravity", "cnx_plain"}, []platforms.Integration{named, migrated, plain})

	lifecycle.Recheck(platformconnections.Connection{ID: "cnx_named", Kind: "antigravity"})
	// Migrated connections skip InspectConnection, but an explicit recheck
	// still reaches their adapter.
	lifecycle.Recheck(platformconnections.Connection{ID: "antigravity", Kind: "antigravity", LegacyKind: "antigravity"})
	lifecycle.Recheck(platformconnections.Connection{ID: "cnx_plain", Kind: "claudecode"})
	lifecycle.Recheck(platformconnections.Connection{ID: "cnx_unbound", Kind: "antigravity"})
	if named.refreshed != 1 || migrated.refreshed != 1 {
		t.Fatalf("refreshed named=%d migrated=%d, want 1 each", named.refreshed, migrated.refreshed)
	}
	if _, err := lifecycle.Inspect(t.Context(), platformconnections.Connection{ID: "cnx_named", Kind: "antigravity", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if named.refreshed != 1 {
		t.Fatalf("routine inspection refreshed the catalog (%d)", named.refreshed)
	}
}
