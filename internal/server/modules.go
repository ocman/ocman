package server

import (
	"context"
	"fmt"
	"net/http"
	"sync"

	"github.com/ocman/ocman/internal/agentui"
	"github.com/ocman/ocman/internal/analytics"
	"github.com/ocman/ocman/internal/artifacts"
	"github.com/ocman/ocman/internal/asides"
	"github.com/ocman/ocman/internal/composerattachments"
	"github.com/ocman/ocman/internal/connectionsmod"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/factorymod"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/inbox"
	"github.com/ocman/ocman/internal/keybindings"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/notifications"
	"github.com/ocman/ocman/internal/otelsettings"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/platforms/opencode/api"
	"github.com/ocman/ocman/internal/platforms/owned"
	"github.com/ocman/ocman/internal/pluginsmod"
	"github.com/ocman/ocman/internal/projectforge"
	"github.com/ocman/ocman/internal/prworkflow"
	"github.com/ocman/ocman/internal/remote"
	"github.com/ocman/ocman/internal/remotesmod"
	"github.com/ocman/ocman/internal/resourcemod"
	"github.com/ocman/ocman/internal/routines"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/sessionhandoff"
	"github.com/ocman/ocman/internal/sessionlifecycle"
	"github.com/ocman/ocman/internal/sharing"
	"github.com/ocman/ocman/internal/sourcecontrol"
	"github.com/ocman/ocman/internal/state"
	"github.com/ocman/ocman/internal/statebackups"
	"github.com/ocman/ocman/internal/tasksvc"
	"github.com/ocman/ocman/internal/termmod"
	"github.com/ocman/ocman/internal/tmuxmod"
	"github.com/ocman/ocman/internal/usagecollection"
	"github.com/ocman/ocman/internal/webhook"
	"github.com/ocman/ocman/internal/worktreecleanup"
)

// modules lists the feature modules this server mounts. Routes, startup,
// background work and MCP tools iterate it; append a module here to mount it.
func (s *Server) modules() []module.Module {
	// Auto-approve first: it seeds the judge delay, which ran before every
	// other startup step. Plugins next: their discovery came after it.
	mods := []module.Module{s.autoapproveModule(), s.pluginsModule(), s.factoryModule(), s.sessionTitlesModule()}
	mods = append(mods, &agentui.Module{}, s.backgroundTasksModule(), &resourcemod.Module{
		ResolveOwner: s.resolveOwner,
		Sessions:     s.resourceSessions,
		Machines:     s.machineTargets,
	})
	mods = append(mods, &keybindings.Module{}, s.sourceControlModule(), s.prWorkflowModule(), connectionsmod.NewModule(connectionsmod.Deps{ResolveOwner: s.resolveConnectionOwner, Privileged: s.isPrivilegedRequest}))
	mods = append(mods, s.worktreeCleanupModule())
	mods = append(mods, s.handoffModule())
	if m := s.asidesModule(); m != nil {
		mods = append(mods, m)
	}
	mods = append(mods, s.usageCollectionModule(), &otelsettings.Module{Store: s.stateDB}, s.promptSuggestionsModule())
	mods = append(mods, s.sidebarModules()...)
	mods = append(mods, s.sessionUpdatesModule())
	if s.historyIngest != nil {
		mods = append(mods, s.historyIngest)
	}
	if m := s.routinesModule(); m != nil {
		mods = append(mods, m)
	}
	if m := s.idleProjectsModule(); m != nil {
		mods = append(mods, m)
	}
	if m := s.webhooksModule(); m != nil {
		mods = append(mods, m)
	}
	if m := s.artifactsModule(); m != nil {
		mods = append(mods, m)
	}
	if m := s.inboxModule(); m != nil {
		mods = append(mods, m)
	}
	if m := s.sharingModule(); m != nil {
		mods = append(mods, m)
	}
	mods = append(mods, s.notificationsModule(), s.snoozeModule(), s.autoArchiveModule(), composerattachments.NewSweeper(), statebackups.New(s.stateDB), s.platformSettingsModule(), s.favoritesModule(), s.sessionModelsModule(), s.projectsModule())
	if recovery := s.sessionRecoveryModule(); recovery != nil {
		mods = append(mods, recovery)
	}
	return append(mods, s.tmuxModule(), s.filesystemModule(), s.projectForgeModule(), s.previewsModule(), s.analyticsModule(), s.termModule(), s.gitModule(), s.remotesModule(), s.sessionLifecycleModule(), s.queueModule(), s.convStreamModule())
}

// tmuxModule is stateless, so it is rebuilt on each call.
func (s *Server) tmuxModule() *tmuxmod.Module {
	return tmuxmod.NewModule(tmuxmod.Deps{
		Local:        func() hostsvc.Host { return s.router().Local() },
		ResolveOwner: s.resolveOwner,
	})
}

// termModule is stateless, so it is rebuilt on each call.
func (s *Server) termModule() *termmod.Module {
	return termmod.NewModule(termmod.Deps{
		ResolveOwner: s.resolveOwner,
		Privileged:   s.isPrivilegedRequest,
	})
}

// remotesModule reads the manager and access at call time, so
// SetRemoteManager and WithRemoteAccess after New still take effect.
func (s *Server) remotesModule() *remotesmod.Module {
	d := remotesmod.Deps{
		Manager: func() remotesmod.Manager {
			if s.remotes == nil {
				return nil // untyped: a nil *remote.Manager would pass the module's nil check
			}
			return s.remotes
		},
		Access: func() remotesmod.Access { return s.remoteAccess },
	}
	if s.stateDB != nil {
		d.Identity = s.stateDB // untyped nil otherwise
		d.Managed = s.stateDB
	}
	return remotesmod.NewModule(d)
}

// ModuleSchemas lists the state.db schemas feature modules own; main passes
// them to state.Open, which migrates them in this order. A module that adds
// a table declares a state.ModuleSchema in its package and appends it here.
func ModuleSchemas() []state.ModuleSchema {
	return []state.ModuleSchema{notifications.Schema, pluginsmod.Schema, analytics.Schema, usagecollection.Schema, tasksvc.Schema, sessioncatalog.Schema, owned.ReferenceSchema, sourcecontrol.Schema, prworkflow.Schema, worktreecleanup.Schema, sessionlifecycle.Schema, platformconnections.Schema, sessionhandoff.Schema, asides.Schema}
}

// projectForgeModule exists without a state DB too: templates then serve
// the defaults. Owner, forge clients and platforms are read at call time.
func (s *Server) projectForgeModule() *projectforge.Module {
	return s.projectForgeMod.get(func() *projectforge.Module {
		d := projectforge.Deps{
			Owner:             s.resolveOwner,
			ResolveForge:      s.resolveForge,
			KnowsForgejo:      s.knowsForgejo,
			CreatePlatform:    s.createPlatform,
			Registered:        s.platformRegistered,
			Sessions:          s.sessions,
			LinkPR:            s.linkLaunchedPR,
			PRSessions:        s.prLinkedSessions,
			SidebarPRSessions: s.sidebarPRLinkedSessions,
			SidebarUpstreams:  s.sidebarUpstreams,
		}
		if s.stateDB != nil {
			d.Store = s.stateDB // untyped nil otherwise
		}
		return projectforge.NewModule(d)
	})
}

// bus delivers server events to every module that subscribes; built on
// first use, after which the module set is fixed.
func (s *Server) bus() *module.Bus {
	return s.busV.get(func() *module.Bus {
		b := &module.Bus{}
		for _, m := range s.modules() {
			if sub, ok := m.(module.Subscriber); ok {
				sub.Subscribe(b)
			}
		}
		return b
	})
}

// factoryModule exists without a state DB too: Factory then answers that
// it is unavailable rather than 404.
func (s *Server) factoryModule() *factorymod.Module {
	return s.factoryMod.get(func() *factorymod.Module {
		return s.newFactoryModule(nil)
	})
}

// newFactoryModule builds Factory over svc, or over the native service
// when svc is nil.
func (s *Server) newFactoryModule(svc factorymod.Service) *factorymod.Module {
	return factorymod.NewModule(factorymod.Deps{
		Store:    s.stateDB,
		Service:  svc,
		Registry: registryRef{s},
		Router:   s.router,
		Sessions: s.sessions,
		Enqueue: func(ctx context.Context, platform string, forceQueue bool, req platforms.SendMessageRequest) error {
			return s.enqueueConversation(ctx, platform, forceQueue, req)
		},
		ResolveForge:   s.resolveForge,
		ResolveProject: factoryProjectResolver{s}.ResolveLocalProject,
		OpenCodeAuth:   func() ocapi.Auth { return s.openCodeAuth },
		MCPURL:         s.mcpServerURL,
		CreatePlatform: s.createPlatform,
		Enabled:        s.factoryBetaEnabled,
	})
}

func (s *Server) sharingModule() *sharing.Module {
	return s.sharingMod.get(func() *sharing.Module {
		if s.stateDB == nil {
			return nil
		}
		return sharing.NewModule(sharing.Deps{
			Store:       s.stateDB,
			Session:     s.resolvePlatformForSession,
			Platform:    func(id platforms.ID) (platforms.Platform, bool) { return s.registry.Get(id) },
			RelayURL:    func() string { return s.relayURL },
			RelaySource: func() string { return s.relaySource },
		})
	})
}

func (s *Server) inboxModule() *inbox.Module {
	return s.inboxMod.get(func() *inbox.Module {
		if s.stateDB == nil {
			return nil
		}
		return s.newInboxModule(func() inbox.Remotes {
			if s.remotes == nil {
				return nil // untyped: a nil *remote.Manager would pass the module's nil check
			}
			return s.remotes
		})
	})
}

func (s *Server) newInboxModule(remotes func() inbox.Remotes) *inbox.Module {
	return inbox.NewModule(inbox.Deps{
		FactoryEnabled: s.factoryBetaEnabled,
		InstanceID:     func() string { return s.remoteAccess.InstanceID },
		Store:          s.stateDB,
		Remotes:        remotes,
		Platform:       s.registry.PermissionPlatform,
		EnsurePending: func(adapter platforms.Platform, sessionID string, prompts []platforms.LivePrompt) {
			s.autoapproveModule().EnsurePending(adapter, sessionID, prompts)
		},
		SessionTitle: s.sessionTitle,
		Broadcast:    s.broadcastGlobalEvent,
	})
}

// notifyPermissionInbox and resolvePermissionInbox are the permission
// pipeline's hooks into the Inbox; no-ops without a state DB.
func (s *Server) notifyPermissionInbox(permission state.InboxPermission) {
	if m := s.inboxModule(); m != nil {
		m.NotifyPermission(permission)
	}
	s.wakeNotifications()
}

func (s *Server) resolvePermissionInbox(ctx context.Context, platform, sessionID, permissionID string) {
	if m := s.inboxModule(); m != nil {
		m.ResolvePermission(ctx, platform, sessionID, permissionID)
	}
}

// artifactsModule reads server state (auth, relay, public URL) at call
// time, so options applied after New still take effect.
func (s *Server) artifactsModule() *artifacts.Module {
	return s.artifactMod.get(func() *artifacts.Module {
		if s.stateDB == nil {
			return nil
		}
		return artifacts.NewModule(artifacts.Deps{
			Store:          s.stateDB,
			ResolveProject: factoryProjectResolver{s}.ResolveLocalProject,
			Projects:       func(ctx context.Context) ([]db.ProjectStats, error) { return s.router().Local().Projects(ctx) },
			Descendants:    s.sessionDescendants,
			FileAuth:       s.requireArtifactFileAuth,
			SignFileURL:    s.signArtifactFileURL,
			RelayURL:       func() string { return s.relayURL },
			Broadcast:      s.broadcastGlobalEvent,
		})
	})
}

// webhooksModule dispatches to routines, so it exists only beside them.
func (s *Server) webhooksModule() *webhook.Module {
	return s.webhookMod.get(func() *webhook.Module {
		svc := s.routineService()
		if svc == nil {
			return nil
		}
		return webhook.NewModule(webhook.Deps{
			Store: s.stateDB, Routines: svc, RelayURL: func() string { return s.relayURL },
		})
	})
}

// routinesModule needs a state DB. Built once, on first use, like router().
func (s *Server) routinesModule() *routines.Module {
	return s.routineMod.get(func() *routines.Module {
		if s.stateDB == nil {
			return nil
		}
		return routines.NewModule(routines.Deps{
			Store: s.stateDB, Router: s.router(), Sessions: s.sessions, Platforms: s.registry,
			ResolvePlatform:   s.routinePlatform,
			NormalizeUpstream: remote.NormalizeUpstream,
			ProjectCatalog:    func(ctx context.Context) ([]db.ProjectStats, error) { return s.projectsModule().Catalog(ctx) },
		})
	})
}

func (s *Server) routineService() *routines.Service {
	if m := s.routinesModule(); m != nil {
		return m.Service()
	}
	return nil
}

func (s *Server) mountModules(mux *http.ServeMux) {
	for _, m := range s.modules() {
		m.Routes(moduleRouter{s: s, mux: mux})
	}
}

// Starters get the cancellable server context; one whose initialization must
// outlive a cancelled startup detaches it itself.
func (s *Server) startModules(ctx context.Context, workers *sync.WaitGroup) error {
	return startModules(ctx, s.modules(), workers)
}

func startModules(ctx context.Context, mods []module.Module, workers *sync.WaitGroup) error {
	for _, m := range mods {
		if st, ok := m.(module.Starter); ok {
			if err := st.Start(ctx); err != nil {
				return fmt.Errorf("starting %s: %w", m.Name(), err)
			}
		}
	}
	for _, m := range mods {
		if r, ok := m.(module.Runner); ok {
			workers.Go(func() { r.Run(ctx) })
		}
	}
	return nil
}

// launchFactory starts Factory dispatch once the MCP listener is up, because
// its sessions verify their ocman MCP connection; while the beta setting is
// off, dispatch waits until it is enabled. The returned func stops it after
// the listeners shut down; a failed launch is not closed.
func (s *Server) launchFactory(ctx context.Context) (func(), error) {
	f := s.factoryModule()
	if err := f.Launch(ctx); err != nil {
		return func() {}, fmt.Errorf("starting %s: %w", f.Name(), err)
	}
	return f.Close, nil
}

// pluginsModule exists without a state DB too: plugin routes then answer
// that plugins are unavailable rather than 404.
func (s *Server) pluginsModule() *pluginsmod.Module {
	return s.pluginsMod.get(func() *pluginsmod.Module {
		return pluginsmod.NewModule(pluginsmod.Deps{
			Store:          s.stateDB,
			Local:          func() hostsvc.Host { return s.router().Local() },
			CreatePlatform: s.createPlatform,
			Platform: func(id string) (platforms.Platform, bool) {
				if s.registry == nil {
					return nil, false
				}
				return s.registry.Get(platforms.ID(id))
			},
			Sessions:         s.sessions,
			CheckToolRuntime: s.checkPluginToolRuntime,
			Enqueue: func(ctx context.Context, platform string, forceQueue bool, req platforms.SendMessageRequest) error {
				return s.enqueueConversation(ctx, platform, forceQueue, req)
			},
			Binding: s.pluginSessionBinding,
			Adapter: s.adapterForSession,
			Remotes: func() pluginsmod.Remotes {
				if s.remotes == nil {
					return nil // untyped: a nil *remote.Manager would pass the module's nil check
				}
				return s.remotes
			},
			PublicURL:        s.publicURL,
			SessionURL:       s.publicSessionURL,
			ProjectDirectory: s.projectDirectory(),
			LiveCatalog:      s.liveCatalog,
		})
	})
}

func (s *Server) stopPluginProcesses() { s.pluginsModule().Stop() }

// RemotePluginOperation runs only owner-local operations after gRPC
// authentication; it is the remote server's plugin handler.
func (s *Server) RemotePluginOperation(ctx context.Context, req remote.PluginRequest) remote.PluginResponse {
	return s.pluginsModule().RemoteOperation(ctx, req)
}

func (s *Server) routePluginOperation(ctx context.Context, owner string, req remote.PluginRequest) remote.PluginResponse {
	return s.pluginsModule().RouteOperation(ctx, owner, req)
}

// replyToConversation is the session.changed recovery for a terminal turn
// whose idle edge never arrived; the idle edge itself reaches the module
// through the bus.
func (s *Server) replyToConversation(ctx context.Context, platformID, sessionID string) {
	s.pluginsModule().ReplyToConversation(ctx, platformID, sessionID)
}

// replyToSession is the same recovery for session.v1 completed turns.
func (s *Server) replyToSession(ctx context.Context, platformID, sessionID string) {
	s.pluginsModule().ReplyToSession(ctx, platformID, sessionID)
}

// conversationPromptNeedsUser is fired by the permission pipeline after it
// decided a prompt is the user's, never on the raw ask.
func (s *Server) conversationPromptNeedsUser(platformID, sessionID, kind, requestID string) {
	s.pluginsModule().PromptNeedsUser(platformID, sessionID, kind, requestID)
}
