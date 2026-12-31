package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/copilot"
	"github.com/ocman/ocman/internal/platforms/platformtest"
	"github.com/ocman/ocman/internal/server"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sessionsvc"
	"github.com/ocman/ocman/internal/state/statetest"
	"github.com/ocman/ocman/internal/statev2"
)

type legacyInspectionNative struct {
	*platformtest.Fake
	source string
}

func (p *legacyInspectionNative) HistoryIdentity(context.Context) (platforms.HistoryIdentity, error) {
	return platforms.HistoryIdentity{Platform: string(p.ID()), SourceKey: p.source}, nil
}
func (*legacyInspectionNative) InspectConnection(context.Context) (platforms.ConnectionInspection, error) {
	return platforms.ConnectionInspection{Message: "Machine configuration is not an isolated named account"}, nil
}

func TestSavedMigratedMachineReadinessDoesNotRequireNamedIsolation(t *testing.T) {
	for name, tc := range map[string]struct {
		kind            string
		migrated, ready bool
	}{
		"migrated":     {"claudecode", true, true},
		"new-existing": {"claudecode", false, false},
		// GitHub Copilot had no users before connections, whose setup to keep.
		"seeded Copilot": {copilot.ID, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			kind, migrated := tc.kind, tc.migrated
			core := statetest.Open(t, server.ModuleSchemas()...)
			history, err := statev2.Open(filepath.Join(t.TempDir(), "history.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = history.Close() })
			directory := t.TempDir()
			store := platformconnections.New(core).WithCopilotDirectory(directory)
			input := platformconnections.Input{Kind: kind, Name: "Machine", Configuration: "existing", Directory: directory, Enabled: true}
			seed := platformconnections.Seed{ExistingInstallation: migrated}
			if migrated {
				seed.Connections = []platformconnections.Input{input}
				seed.DefaultKind = kind
			}
			if _, err := store.Initialize(t.Context(), seed); err != nil {
				t.Fatal(err)
			}
			var c platformconnections.Connection
			if migrated {
				c, err = store.Legacy(t.Context(), kind)
			} else {
				c, err = store.Create(t.Context(), input)
			}
			if err != nil {
				t.Fatal(err)
			}
			created, sent := 0, 0
			p := &legacyInspectionNative{Fake: &platformtest.Fake{PlatformID: kind, CreateSessionFn: func(platforms.CreateSessionRequest) (*platforms.CreateSessionResponse, error) {
				created++
				return &platforms.CreateSessionResponse{ID: "native-created"}, nil
			}, SendMessageFn: func(req platforms.SendMessageRequest) error {
				if req.SessionID != "native-created" {
					t.Fatal("native identity rewritten")
				}
				sent++
				return nil
			}}, source: c.Directory}
			registry := platforms.NewRegistry()
			router := platformconnections.NewRouter(store)
			if _, err := composeConnectionSessionCore(t.Context(), core, history, registry, []platforms.Integration{p}, "owner", []platforms.ID{platforms.ID(c.ID)}, store, router); err != nil {
				t.Fatal(err)
			}
			catalogue, err := sessioncatalog.New(core)
			if err != nil {
				t.Fatal(err)
			}
			svc := sessionsvc.New(registry, sessionsvc.Hooks{})
			if err := svc.WithConnections(router, catalogue, "owner"); err != nil {
				t.Fatal(err)
			}
			response, err := svc.Create(t.Context(), c.ID, platforms.CreateSessionRequest{Directory: t.TempDir(), Creation: &platforms.CreationIdentity{RequestKey: "start", Origin: "user"}})
			if !tc.ready {
				if !errors.Is(err, platformconnections.ErrUnavailable) || created != 0 {
					t.Fatalf("account bypassed strict inspection: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("migrated create rejected: %v", err)
			}
			if err := svc.SendMessage(t.Context(), c.ID, platforms.SendMessageRequest{SessionID: response.ID, Message: "hello"}); err != nil {
				t.Fatal(err)
			}
			if created != 1 || sent != 1 {
				t.Fatalf("native calls create=%d send=%d", created, sent)
			}
		})
	}
}
