package server

import (
	"context"
	"fmt"
	"github.com/ocman/ocman/internal/analytics"
	"github.com/ocman/ocman/internal/autoapprove"
	"github.com/ocman/ocman/internal/autoarchive"
	"github.com/ocman/ocman/internal/favorites"
	"github.com/ocman/ocman/internal/filesystem"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/httpx"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platformconnections"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/sessioncatalog"
	"github.com/ocman/ocman/internal/snooze"
	"github.com/ocman/ocman/internal/state"
	"net/http"
	"sync"
)

// lazy holds a value built once, on first use (see "Feature modules" in
// AGENTS.md). A test may store one with set before that first use; the
// builder then never runs.
type lazy[T comparable] struct {
	once sync.Once
	v    T
}

// get returns the stored value, building it on the first call unless one
// was set. A builder may return the zero value (a module that needs a
// state DB); that answer is kept too.
func (l *lazy[T]) get(build func() T) T {
	l.once.Do(func() {
		var zero T
		if l.v == zero {
			l.v = build()
		}
	})
	return l.v
}

// finalizeLocalHost cancels and joins the local host's detached work
// (worktree naming, shared runtime launches) after workers join and before
// the caller closes state.db.
func (s *Server) finalizeLocalHost() {
	if f, ok := s.router().Local().(module.Finalizer); ok {
		f.Finalize()
	}
}

func finalizeModules(mods []module.Module) {
	for i := len(mods) - 1; i >= 0; i-- {
		if f, ok := mods[i].(module.Finalizer); ok {
			f.Finalize()
		}
	}
}

// The module is stateless, so each lifecycle entry can use a fresh value.
func (s *Server) snoozeModule() *snooze.Module {
	return snooze.NewModule(snooze.Deps{
		Store:     s.stateDB,
		Validate:  s.validateSnooze,
		Broadcast: s.broadcastSnooze,
		Supersede: s.deferredArchives.supersede,
	})
}

// autoArchiveModule is stateless, so it is rebuilt on each call. Its worker
// starts with the other session consumers, after identity cutover.
func (s *Server) autoArchiveModule() *autoarchive.Module {
	return autoarchive.NewModule(autoarchive.Deps{
		ArchiveBindings: func(ctx context.Context) (map[string]state.Key, error) {
			return s.handoffModule().ArchiveBindings(ctx, s.sessionStatePlatform)
		},
		Store:         s.stateDB,
		Entries:       s.registry.Entries,
		Local:         func() hostsvc.Host { return s.router().Local() },
		StoredHistory: s.hasStoredHistory,
		SessionReady: func(id string) bool {
			remoteID, _ := platforms.SplitPlatformID(id)
			return remoteID != "" || s.historyIngest == nil || s.historyIngest.InitialImportReady(id)
		},
	})
}

// analyticsModule exists without either database: its routes then answer
// as they did before the extraction (501, 503 or an empty list).
func (s *Server) analyticsModule() *analytics.Module {
	return s.analyticsMod.get(func() *analytics.Module {
		return analytics.NewModule(analytics.Deps{
			Platforms: func() []platforms.Platform {
				if s.registry == nil {
					return nil
				}
				return s.registry.Platforms()
			},
			SubscriptionSources: s.subscriptionSources,
			HistoryAnalytics:    func() *analytics.HistoryAnalytics { return s.historyAnalytics },
			SessionIdentity:     s.historySessionPublicID,
			SessionOrigins: func(ctx context.Context, keys [][3]string) (map[[3]string]string, error) {
				catalog, err := sessioncatalog.New(s.stateDB)
				if err != nil {
					return nil, err
				}
				return catalog.AnalyticsOrigins(ctx, keys)
			},
			Store:          s.stateDB,
			RecordActivity: s.usageCollectionModule().RecordActivity,
			Version:        func() string { return s.version },
			TypeSafeConfigured: func(ctx context.Context) (bool, error) {
				if s.stateDB == nil {
					return false, nil
				}
				config, err := autoapprove.LoadJudgeEndpoint(ctx, s.stateDB)
				return config.HostedTypeSafe(), err
			},
		})
	})
}

// Subscription reporting remains owner-local. Resolve names and enabled intent
// at read time, rather than caching mutable configuration with account quotas.
func (s *Server) subscriptionSources(ctx context.Context) ([]analytics.SubscriptionSource, error) {
	if s.registry == nil {
		return nil, nil
	}
	var named map[string]platformconnections.Connection
	if s.connectionStore != nil {
		collection, err := s.connectionStore.Read(ctx)
		if err != nil {
			return nil, err
		}
		named = make(map[string]platformconnections.Connection, len(collection.Connections))
		for _, c := range collection.Connections {
			named[c.ID] = c
		}
	}
	var sources []analytics.SubscriptionSource
	for _, entry := range s.registry.Entries() {
		if owner, _ := platforms.SplitPlatformID(string(entry.Key)); owner != "" {
			continue
		}
		name := entry.Platform.DisplayName()
		if named != nil {
			c, ok := named[string(entry.Key)]
			if !ok || !c.Enabled || c.Removed {
				continue
			}
			name = c.Name
		}
		sources = append(sources, analytics.SubscriptionSource{Key: entry.Key, Name: name, Platform: entry.Platform})
	}
	return sources, nil
}

// filesystemModule exists without a state DB too: browsing and repository
// reads need none, and signed files then fail as before.
func (s *Server) filesystemModule() *filesystem.Module {
	return s.filesystemMod.get(func() *filesystem.Module {
		return filesystem.NewModule(filesystem.Deps{
			Store:             s.stateDB,
			Owner:             s.repoFilesOwner,
			PublishedResource: s.proxyPublishedResource,
		})
	})
}

// repoFilesOwner requires an explicit remoteId, so a disconnected remote
// fails closed (503) instead of reading the hub's checkout.
func (s *Server) repoFilesOwner(w http.ResponseWriter, r *http.Request) (string, filesystem.RepoFiles, bool) {
	dir, ok := httpx.AbsDir(w, r)
	if !ok {
		return "", nil, false
	}
	remoteID, ok := httpx.RemoteID(w, r.URL.Query().Get("remoteId"))
	if !ok {
		return "", nil, false
	}
	host, ok := s.resolveOwner(w, dir, remoteID)
	if !ok {
		return "", nil, false
	}
	return dir, host, true
}

// favoritesModule is stateless, so it is rebuilt on each call.
func (s *Server) favoritesModule() *favorites.Module {
	d := favorites.Deps{ResolvePlatform: s.favoritePlatform, Changed: s.sessionModelsModule().Expire}
	if s.stateDB != nil {
		d.Store = s.stateDB // untyped nil otherwise
	}
	return favorites.NewModule(d)
}

// Favorites retain the native namespace read by model catalogs, even when
// the picker sends a named connection. Legacy native names remain valid while
// a matching adapter is registered, without selecting an execution account.
func (s *Server) favoritePlatform(id string) (string, bool) {
	if s.registry == nil {
		return "", false
	}
	if _, ok := s.registry.Get(platforms.ID(id)); ok {
		return s.sessionStatePlatform(id), true
	}
	for _, entry := range s.registry.Entries() {
		if s.sessionStatePlatform(string(entry.Key)) == id {
			return id, true
		}
	}
	return "", false
}

// platformRegistered reports whether id names a registered platform.
func (s *Server) platformRegistered(id string) bool {
	if s.registry == nil {
		return false
	}
	_, ok := s.registry.Get(platforms.ID(id))
	return ok
}

// Routines share the composer's owner/account selection, including named
// connection defaults. Never fall back from a disconnected explicit owner.
func (s *Server) routinePlatform(ctx context.Context, remoteID, requested, model string) (string, error) {
	host, ok := s.router().LookupRemote(remoteID)
	if !ok {
		return "", fmt.Errorf("routine target %q is unavailable", remoteID)
	}
	id, _, err := s.createPlatform(ctx, host, requested, model)
	if err != nil {
		return "", err
	}
	if _, err := s.sessions.ResolvePlatformID(ctx, id); err != nil {
		return "", err
	}
	return id, nil
}

// factoryAttemptID tags one session detail the way applySessionState tags the
// list. Lookup failures must not be mistaken for an untagged session. The
// probe set is the detail's own and parent identities under both the route
// platform and its folded state platform, so tag values match the full-map
// read while the query stays constant-size.
func (s *Server) factoryAttemptID(ctx context.Context, platform, sessionID, parentID string) (string, error) {
	if s.stateDB == nil {
		return "", nil
	}
	statePlatform := s.sessionStatePlatform(platform)
	keys := []state.Key{{Platform: platform, SessionID: sessionID}, {Platform: statePlatform, SessionID: sessionID}}
	if parentID != "" && parentID != sessionID {
		keys = append(keys, state.Key{Platform: platform, SessionID: parentID}, state.Key{Platform: statePlatform, SessionID: parentID})
	}
	tags, err := s.stateDB.FactorySessionsFor(ctx, keys)
	if err != nil {
		return "", err
	}
	if attemptID := s.sessionAssociationID(tags, platform, sessionID); attemptID != "" {
		return attemptID, nil
	}
	return s.sessionAssociationID(tags, platform, parentID), nil
}
