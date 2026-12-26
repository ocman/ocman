package app

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platformconnections"
	ocapi "github.com/ocman/ocman/internal/platforms/opencode/api"
	ocv2 "github.com/ocman/ocman/internal/platforms/opencode/apiv2"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/state/statetest"
)

// inheritedRuntime answers probes for one existing server until it is stopped.
type inheritedRuntime struct {
	factoryRuntime
	existing string
	gone     bool
	events   []string
}

func (r *inheritedRuntime) Launch(ctx context.Context, s ocruntime.LaunchSpec) (*ocruntime.Instance, error) {
	r.events = append(r.events, "launch")
	return r.factoryRuntime.Launch(ctx, s)
}
func (r *inheritedRuntime) Probe(_ context.Context, inst *ocruntime.Instance) error {
	if r.gone && inst.ID == r.existing {
		return ocruntime.ErrProbeUnreachable
	}
	return nil
}
func (r *inheritedRuntime) Stop(_ context.Context, inst *ocruntime.Instance) error {
	r.events = append(r.events, "stop "+inst.ID)
	return nil
}

// machineOpenCode is a migrated machine connection with an isolated home.
func machineOpenCode(t *testing.T, dbPath string, runtime ocruntime.Runtime) (connectionFactory, platformconnections.Connection) {
	t.Helper()
	core := statetest.Open(t, platformconnections.Schema)
	store := platformconnections.New(core)
	if _, err := store.Initialize(t.Context(), platformconnections.Seed{ExistingInstallation: true, DefaultKind: "opencode",
		Connections: []platformconnections.Input{{Kind: "opencode", Name: "Machine", Configuration: "existing", Directory: t.TempDir(), Enabled: true}}}); err != nil {
		t.Fatal(err)
	}
	c, err := store.Legacy(t.Context(), "opencode")
	if err != nil {
		t.Fatal(err)
	}
	return connectionFactory{state: core, dataDir: t.TempDir(), openCodeDB: dbPath,
		runtimeBuilder: func(ocruntime.NativeConnectionConfig, ocapi.Auth) (ocruntime.Runtime, error) { return runtime, nil }}, c
}

func isolateMachineHome(t *testing.T) {
	t.Helper()
	for _, name := range []string{"HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, t.TempDir())
	}
}

func TestMachineOpenCodeInheritsServerFromBeforeConnections(t *testing.T) {
	for _, gone := range []bool{false, true} {
		isolateMachineHome(t)
		path := filepath.Join(t.TempDir(), "opencode.db")
		createOpenCodeDB(t, path)
		runtime := &inheritedRuntime{existing: "old-server", gone: gone}
		f, c := machineOpenCode(t, path, runtime)
		root := local.OpenCodeMachineRoot(path)
		if err := f.state.UpsertManagedOpencode(t.Context(), root, state.ManagedInstance{Endpoint: "http://127.0.0.1:48392", Kind: ocruntime.KindNativeTmux, RuntimeID: "old-server"}, time.Now()); err != nil {
			t.Fatal(err)
		}
		// The second start finds the server through the connection's record.
		for range 2 {
			p, err := f.openCode(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			p.(*openCodeConnection).Close()
		}
		want := 0
		if gone {
			want = 1
		}
		if runtime.launches != want || gone && (len(runtime.events) != 2 || runtime.events[0] != "stop old-server") || !gone && len(runtime.events) != 0 {
			t.Fatalf("gone=%v: launches=%d events=%v", gone, runtime.launches, runtime.events)
		}
		if _, found, err := f.state.GetManagedOpencode(t.Context(), root); err != nil || found {
			t.Fatalf("server still recorded twice: %v %v", found, err)
		}
	}
}

// An interrupted takeover leaves the server recorded once, so a later start can
// still take it over.
func TestMachineOpenCodeTakeoverIsAtomic(t *testing.T) {
	isolateMachineHome(t)
	path := filepath.Join(t.TempDir(), "opencode.db")
	createOpenCodeDB(t, path)
	runtime := &inheritedRuntime{existing: "old-server"}
	f, c := machineOpenCode(t, path, runtime)
	root := local.OpenCodeMachineRoot(path)
	if err := f.state.UpsertManagedOpencode(t.Context(), root, state.ManagedInstance{Endpoint: "http://127.0.0.1:48392", Kind: ocruntime.KindNativeTmux, RuntimeID: "old-server"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.state.SQL().Exec(`CREATE TRIGGER interrupt BEFORE DELETE ON managed_opencode BEGIN SELECT RAISE(ABORT, 'interrupted'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.openCode(t.Context(), c); err == nil {
		t.Fatal("interrupted takeover succeeded")
	}
	store, err := platformconnections.NewRuntimeStore(t.Context(), f.state, c)
	if err != nil {
		t.Fatal(err)
	}
	if roots, err := store.ListManagedProviders(t.Context(), "opencode"); err != nil || len(roots) != 0 {
		t.Fatalf("server recorded twice: %v %v", roots, err)
	}
	if _, found, err := f.state.GetManagedOpencode(t.Context(), root); err != nil || !found {
		t.Fatalf("server record lost: %v %v", found, err)
	}
	if _, err := f.state.SQL().Exec(`DROP TRIGGER interrupt`); err != nil {
		t.Fatal(err)
	}
	p, err := f.openCode(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	p.(*openCodeConnection).Close()
	inst, found, err := store.GetManagedProvider(t.Context(), "opencode", root)
	if err != nil || !found || inst.RuntimeID != "old-server" || inst.Endpoint != "http://127.0.0.1:48392" || len(runtime.events) != 0 {
		t.Fatalf("retry: %+v %v %v, events %v", inst, found, err, runtime.events)
	}
}

func TestMachineOpenCodeRejectsUnusableDatabaseBeforeSideEffects(t *testing.T) {
	isolateMachineHome(t)
	empty := filepath.Join(t.TempDir(), "opencode.db")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{empty, filepath.Join(t.TempDir(), "missing.db")} {
		runtime := &factoryRuntime{}
		f, c := machineOpenCode(t, path, runtime)
		if _, err := f.openCode(t.Context(), c); err == nil {
			t.Fatalf("%s accepted", path)
		}
		if entries, err := os.ReadDir(c.Directory); err != nil || len(entries) != 0 || runtime.launches != 0 {
			t.Fatalf("%s: wrote %v, launched %d, %v", path, entries, runtime.launches, err)
		}
	}
}

func TestMachineOpenCodeKeepsUserOwnedSkill(t *testing.T) {
	for _, redirected := range []bool{false, true} {
		isolateMachineHome(t)
		path := filepath.Join(t.TempDir(), "opencode.db")
		createOpenCodeDB(t, path)
		f, c := machineOpenCode(t, path, &factoryRuntime{})
		skills := filepath.Join(c.Directory, "skills")
		mine := filepath.Join(skills, "ocman-routines")
		if redirected {
			if err := os.Symlink(t.TempDir(), skills); err != nil {
				t.Fatal(err)
			}
			mine = skills
		} else if err := os.MkdirAll(mine, 0o700); err != nil {
			t.Fatal(err)
		}
		before, err := os.Lstat(mine)
		if err != nil {
			t.Fatal(err)
		}
		p, err := f.openCode(t.Context(), c)
		if err != nil {
			t.Fatalf("user-owned skill disabled OpenCode: %v", err)
		}
		p.(*openCodeConnection).Close()
		if after, err := os.Lstat(mine); err != nil || !os.SameFile(before, after) {
			t.Fatalf("user path changed: %v", err)
		}
	}
}

// Runtime selection and credentials must agree on whether the database is the
// background service's, however its path is spelled.
func TestMachineOpenCodeRelativeDefaultDatabaseUsesServicePassword(t *testing.T) {
	isolateMachineHome(t)
	path := db.DefaultDBPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	createOpenCodeDB(t, path)
	if err := os.MkdirAll(filepath.Dir(ocv2.ServiceConfigPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ocv2.ServiceConfigPath(), []byte(`{"password":"service-password"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Dir(path))
	f, c := machineOpenCode(t, "./"+filepath.Base(path), &factoryRuntime{})
	auth, err := f.connectionAuth(t.Context(), c)
	got, want := map[string]string{}, map[string]string{}
	auth.AddServerEnv(got)
	ocapi.New("service-password").AddServerEnv(want)
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("credentials differ from the service's: %v", err)
	}
}
