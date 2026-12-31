package app

import (
	"context"
	"fmt"
	"time"

	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/hostsvc/local"
	"github.com/ocman/ocman/internal/ocruntime"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/antigravity"
	claudecode "github.com/ocman/ocman/internal/platforms/claude/transport"
	codextransport "github.com/ocman/ocman/internal/platforms/codex/transport"
	"github.com/ocman/ocman/internal/platforms/copilot"
	"github.com/ocman/ocman/internal/platforms/grok"
	"github.com/ocman/ocman/internal/platforms/junie"
	"github.com/ocman/ocman/internal/platforms/kiro"
	opencode "github.com/ocman/ocman/internal/platforms/opencode/provider"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/pricing"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/statev2"
)

var inspectAntigravityConfiguration = antigravity.InspectConfiguration

var inspectGrokConfiguration = grok.InspectConfiguration
var inspectCopilotConfiguration = copilot.InspectConfiguration

var inspectJunieConfiguration = junie.InspectConfiguration

var inspectKiroConfiguration = kiro.InspectConfiguration

// keepsLegacyReadiness reports whether a connection made from the old platform
// selection is ready once its CLI is found, as before connections existed.
// Kiro and GitHub Copilot are newer than that, and always need their version and
// tmux. Kiro's availability also covers only history.
func keepsLegacyReadiness(c platformconnections.Connection) bool {
	return c.LegacyKind != "" && c.LegacyKind == c.Kind && c.Kind != kiro.ID && c.Kind != copilot.ID
}

func registerRetainedConnections(ctx context.Context, core *state.DB, history *statev2.DB, registry *platforms.Registry, router *platformconnections.Router, store *platformconnections.Store, owner string) error {
	rows, err := store.RetainedConnections(ctx)
	if err != nil {
		return err
	}
	catalogue, err := sessioncatalog.New(core)
	if err != nil {
		return err
	}
	for _, row := range rows {
		c := row.Connection
		if _, exists := registry.Get(platforms.ID(c.ID)); exists {
			continue
		}
		adapter, err := owned.NewRetained(catalogue, history, owner, platforms.HistoryIdentity{Platform: c.Kind, SourceKey: row.SourceKey, Name: c.Name}, pricing.SharedCalculator{})
		if err != nil {
			return err
		}
		keys, err := store.SourceKeys(ctx, c.ID)
		if err != nil {
			return err
		}
		adapter.WithReadSources(keys)
		if err := registry.RegisterConnection(platforms.ID(c.ID), adapter); err != nil {
			return err
		}
		if err := router.BindRead(ctx, c.ID, adapter); err != nil {
			return err
		}
	}
	return nil
}

func connectionLifecycle(factory connectionFactory, router *platformconnections.Router, keys []platforms.ID, native []platforms.Integration) hostsvc.ConnectionLifecycle {
	adapters := map[string]platforms.Integration{}
	for i, key := range keys {
		adapters[string(key)] = native[i]
	}
	starting := func(c platformconnections.Connection) bool {
		return c.Enabled && factory.reloadPending != nil && factory.reloadPending(c.ID) &&
			(adapters[c.ID] == nil || router.AdmissionFenced(c.ID))
	}
	return hostsvc.ConnectionLifecycle{
		Starting: starting,
		Inspect: func(ctx context.Context, c platformconnections.Connection) (hostsvc.ConnectionCheck, error) {
			result := hostsvc.ConnectionCheck{Status: "unchecked", Directory: c.Directory, Checks: []hostsvc.ConnectionCheckItem{}}
			if starting(c) {
				result.Status = hostsvc.ConnectionStarting
				result.Instructions = "Ocman will start this connection when active work on the owning machine finishes."
				return result, nil
			}
			if c.Enabled && adapters[c.ID] == nil {
				// Probing an unbound account cannot make it ready. In particular,
				// polling must not launch an OpenCode inspection runtime while waiting.
				result.Status, result.Instructions = factory.unboundConnection(c)
				return result, nil
			}
			if c.Enabled && router.AdmissionFenced(c.ID) {
				result.Status = "error"
				result.Instructions = "This connection is not accepting new sessions. If it stays unavailable, disable it and enable it again."
				return result, nil
			}
			if c.LegacyKind == "opencode" && c.Kind == "opencode" && adapters[c.ID] == nil {
				return factory.inspectMigratedOpenCode(ctx, c, result)
			}
			var inspection platforms.ConnectionInspection
			var err error
			if p := adapters[c.ID]; p != nil {
				if keepsLegacyReadiness(c) {
					// Migration retains the machine configuration's original readiness
					// contract. Named-account isolation is not retroactive policy.
					inspection.Ready = p.Available(ctx)
					inspection.Message = "Existing machine configuration is unavailable. Check its native CLI and runtime on the owning machine."
					if inspection.Ready {
						inspection.Message = "Existing machine configuration is available. Native authentication settings are unchanged."
					}
					err = ctx.Err()
				} else if inspector, ok := p.(platforms.ConnectionInspector); ok {
					inspection, err = inspector.InspectConnection(ctx)
				} else {
					return result, nil
				}
			} else {
				switch c.Kind {
				case "claudecode":
					inspection, err = claudecode.InspectAccount(ctx, c.Directory, c.DefaultLogin)
				case "codex":
					inspection, err = codextransport.InspectConfiguration(ctx, c.Directory)
				case antigravity.ID:
					inspection, err = inspectAntigravityConfiguration(ctx)
				case grok.ID:
					inspection, err = inspectGrokConfiguration(ctx)
				case junie.ID:
					inspection, err = inspectJunieConfiguration(ctx)
				case kiro.ID:
					inspection, err = inspectKiroConfiguration(ctx)
				case copilot.ID:
					inspection, err = inspectCopilotConfiguration(ctx)
				case "opencode":
					cfg := factory.openCodeConfig(c)
					auth, authErr := factory.connectionAuth(ctx, c)
					if authErr != nil {
						return result, authErr
					}
					runtime, runtimeErr := ocruntime.NewNativeConnectionRuntime(cfg, auth)
					if runtimeErr != nil {
						return result, runtimeErr
					}
					inspection, err = local.InspectOpenCodeConnection(ctx, cfg.RuntimeDir, runtime, func(ctx context.Context, endpoint string) (platforms.ConnectionInspection, error) {
						return opencode.InspectConfiguration(ctx, opencode.ConnectionConfig{Native: cfg, Auth: auth}, endpoint)
					})
				default:
					return result, nil
				}
			}
			if err != nil {
				result.Status = "error"
				return result, err
			}
			result.Account = inspection.AccountLabel
			result.Instructions = inspection.Message
			if !inspection.Ready {
				result.Command = factory.loginCommand(c)
				if result.Command != "" && result.Instructions == "" {
					result.Instructions = "Run this sign-in command on this connection's owning machine, then check again."
				}
			}
			missing := false
			for _, check := range inspection.Prerequisites {
				missing = missing || !check.OK
				result.Checks = append(result.Checks, hostsvc.ConnectionCheckItem{Label: check.Label, OK: check.OK, Detail: check.Detail})
			}
			result.Status = "sign-in-required"
			if inspection.Ready {
				result.Status = "ready"
			} else if missing {
				result.Status = "dependencies-missing"
			} else if !inspection.SignInRequired && c.LegacyKind != c.Kind && !inspection.IsolationSupported {
				result.Status = "error"
			}
			if len(inspection.Prerequisites) == 0 {
				// Prerequisite-only inspections cannot verify an account, so they
				// must not present one as checked.
				result.Checks = append(result.Checks, hostsvc.ConnectionCheckItem{Label: "Native account", OK: inspection.Ready, Detail: inspection.Message})
			}
			if p, ok := adapters[c.ID].(*openCodeConnection); ok && p.host.OpenCodeUsesSharedService() {
				result.Instructions += " Ocman cannot verify the shared OpenCode service's skill directory. To use the bundled MCP skills, add them to the shared service's active OpenCode config under skills/."
			}
			return result, nil
		},
		Recheck: func(c platformconnections.Connection) {
			if r, ok := adapters[c.ID].(platforms.ModelCatalogRefresher); ok {
				r.RefreshModelCatalog()
			}
		},
		Detach: func(ctx context.Context, c platformconnections.Connection, remove func() error) error {
			return router.Detach(ctx, c.ID, func() error {
				if p := adapters[c.ID]; p != nil {
					if err := waitConnectionIdle(ctx, factory.state, c.ID, p); err != nil {
						return err
					}
				}
				return remove()
			})
		},
	}
}

func (f connectionFactory) unboundConnection(c platformconnections.Connection) (status, instructions string) {
	if err := f.buildErrors[c.ID]; err != nil {
		return "error", "This connection could not start: " + err.Error() + ". Fix the cause on the owning machine, then restart Ocman."
	}
	if f.blockedKinds[c.Kind] {
		return "dependencies-missing", "This platform was blocked at startup. See Doctor on the owning machine for details."
	}
	return "error", "Ocman did not schedule this connection to start. Disable it, then enable it again to retry."
}

func waitConnectionIdle(ctx context.Context, db *state.DB, id string, p platforms.Integration) error {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		idle, err := connectionIdle(ctx, db, id, p)
		if err != nil {
			return err
		}
		if idle {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func connectionIdle(ctx context.Context, db *state.DB, id string, p platforms.Integration) (bool, error) {
	queued, err := db.SessionsWithQueuedMessages(ctx)
	if err != nil {
		return false, err
	}
	for _, q := range queued {
		if q.Platform == id || q.Platform == string(p.ID()) {
			return false, fmt.Errorf("%w: connection has queued messages", platformconnections.ErrUnavailable)
		}
	}
	if reader, ok := p.(platforms.ReloadIdleReader); ok {
		return reader.ReloadIdle(ctx)
	}
	rows, err := p.Sessions(ctx, "", 0)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if platforms.ReloadSessionActive(row) {
			return false, nil
		}
	}
	return true, nil
}
