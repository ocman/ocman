package server

import (
	"context"
	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/forge"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/idleprojects"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/projectsmod"
	"github.com/ocman/ocman/internal/sidebar"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

func (s *Server) sidebarUpstreams(owner, dir string) ([]forge.Remote, bool) {
	if _, connected := s.router().LookupRemote(owner); !connected || s.remotes == nil {
		return nil, false
	}
	return s.remotes.CachedForgeRemotes(owner, filepath.Clean(dir), state.ProjectRootForDirectory(filepath.Clean(dir)))
}

func (s *Server) persistSidebarBranches(ctx context.Context, owner string, infos map[string]git.Info, observedAt int64) {
	if owner != "local" || s.historyAnalytics == nil || s.historyAnalytics.Store == nil {
		return
	}
	// A cache write must not queue a Git-info response behind ingestion.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	for directory, info := range infos {
		if err := s.historyAnalytics.Store.SetSidebarBranch(ctx, s.historyOwner, directory, info.Branch, observedAt); err != nil {
			log.WithError(err).Debug("saving sidebar branch observation")
			return
		}
	}
}

// sidebarFlagKeys collects the durable identities whose hub flags decorate a
// page: remote rows, and switched conversations on any owner. Other local rows
// already carry their flags from the owner's sidebar read.
type sidebarFlagKeys struct {
	conversations map[string]state.Key
	sessions      []state.Key
	projects      map[state.ProjectKey]struct{}
}

func newSidebarFlagKeys(conversations map[string]state.Key) *sidebarFlagKeys {
	return &sidebarFlagKeys{conversations: conversations, projects: map[state.ProjectKey]struct{}{}}
}

func (k *sidebarFlagKeys) add(row db.Session, key state.Key) {
	k.sessions = append(k.sessions, key)
	k.projects[projectsmod.ArchiveKey(row.RemoteID, row.Directory)] = struct{}{}
}

func (k *sidebarFlagKeys) addConversations(rows []db.Session) {
	for _, row := range rows {
		if key, ok := k.conversations[row.ID]; ok {
			k.add(row, key)
		}
	}
}

func (k *sidebarFlagKeys) addRemote(rows []db.Session, statePlatform string) {
	for _, row := range rows {
		key, ok := k.conversations[row.ID]
		if !ok {
			key = state.Key{Platform: statePlatform, SessionID: row.ID}
		}
		k.add(row, key)
	}
}

func (s *Server) sidebarFlags(ctx context.Context, keys *sidebarFlagKeys) (state.SidebarFlags, error) {
	if s.stateDB == nil || len(keys.sessions) == 0 {
		return state.SidebarFlags{}, nil
	}
	return s.stateDB.SidebarFlags(ctx, keys.sessions, slices.Collect(maps.Keys(keys.projects)))
}

// Remote execution observations belong to their owner. Display flags belong to
// the hub where the user viewed, pinned, snoozed or archived that remote row.
func applyRemoteSidebarFlags(rows []db.Session, flags state.SidebarFlags, durablePlatform ...string) {
	for i := range rows {
		row := &rows[i]
		key := state.Key{Platform: row.Platform, SessionID: row.ID}
		if len(durablePlatform) > 0 {
			key.Platform = durablePlatform[0]
		}
		applyStoredFlags(row, key, flags)
	}
}

// applyStoredFlags replaces a row's display state with the flags stored under key.
func applyStoredFlags(row *db.Session, key state.Key, flags state.SidebarFlags) {
	seen, known := flags.Seen[key]
	row.SeenTimeUpdated = seen.TimeUpdated
	row.PinnedAt = flags.Pinned[key]
	row.SnoozedUntil = flags.Snoozed[key]
	at, archived := flags.Archived[key]
	sidebar.ApplyFlags(row, sidebar.Flags{Seen: known, SeenInterrupted: seen.Interrupted, Archived: archived, ArchivedAt: at, Mode: flags.Mode,
		ProjectArchivedAt: flags.Projects[projectsmod.ArchiveKey(row.RemoteID, row.Directory)]})
}

// applyConversationFlags replaces a switched conversation's execution flags
// with those stored under its durable key.
func applyConversationFlags(rows []db.Session, keys map[string]state.Key, flags state.SidebarFlags) {
	for i := range rows {
		key, ok := keys[rows[i].ID]
		if !ok {
			continue
		}
		id := rows[i].ID
		rows[i].ID = key.SessionID
		applyRemoteSidebarFlags(rows[i:i+1], flags, key.Platform)
		rows[i].ID = id
	}
}

// committedConversationKey is stateKeyFor for a switched conversation's
// execution. It is a passive read, so it uses committed state and never waits
// on the writer.
func (s *Server) committedConversationKey(ctx context.Context, id string) (state.Key, bool, error) {
	a, err := s.handoffModule().ActiveCommitted(ctx, id)
	if err != nil || a.Root == "" || a.Root == id {
		return state.Key{}, false, err
	}
	original, err := s.handoffModule().OriginalCommitted(ctx, a.Root)
	return state.Key{Platform: s.sessionStatePlatform(original), SessionID: a.Root}, err == nil, err
}

// applyConversationRowFlags is the single-row form of applyConversationFlags
// for compact change events: a switched conversation's execution row must
// carry the flags stored under the conversation's durable key.
func (s *Server) applyConversationRowFlags(ctx context.Context, row *db.Session, conversations map[string]state.Key) error {
	key, ok := conversations[row.ID]
	if s.stateDB == nil || !ok {
		return nil
	}
	mode, err := s.archiveResurfaceMode(ctx)
	if err != nil {
		return err
	}
	st, err := s.stateDB.SessionStateFor(ctx, key.Platform, key.SessionID, projectsmod.ArchiveKey(row.RemoteID, row.Directory))
	if err != nil {
		return err
	}
	row.SeenTimeUpdated, row.PinnedAt, row.SnoozedUntil = st.Seen.TimeUpdated, st.PinnedAt, st.SnoozedUntil
	sidebar.ApplyFlags(row, sidebar.Flags{Seen: st.HasSeen, SeenInterrupted: st.Seen.Interrupted, Archived: st.Archived,
		ArchivedAt: st.ArchivedAtUpdate, Mode: mode, ProjectArchivedAt: st.ProjectArchivedAt})
	return nil
}

func (s *Server) enrichSidebarCreators(ctx context.Context, rows []db.Session, originalPlatforms ...map[string]string) error {
	if s.stateDB == nil || len(rows) == 0 {
		return nil
	}
	var originals map[string]string
	if len(originalPlatforms) > 0 {
		originals = originalPlatforms[0]
	}
	keys := make([]state.Key, len(rows))
	for i, row := range rows {
		platform := row.Platform
		if orig := originals[row.ID]; orig != "" {
			platform = orig
		}
		keys[i] = state.Key{Platform: platform, SessionID: row.ID}
	}
	creators, err := s.stateDB.SessionCreators(ctx, keys)
	if err != nil {
		return err
	}
	for i := range rows {
		if creator, ok := creators[keys[i]]; ok {
			rows[i].Creator = &db.SessionCreator{
				Platform: creator.CreatorPlatform, SessionID: creator.CreatorSessionID, Origin: creator.CreatorOrigin, CreatedAt: creator.CreatedAt,
			}
		}
	}
	return nil
}

// Short frame because it is also a lease. An open but silent stream must not
// keep showing a stale badge for 40 seconds until the global watchdog notices.
func (s *Server) writeNavBadgeRevision(w http.ResponseWriter, rc *http.ResponseController) error {
	if s.stateDB == nil {
		return nil
	}
	revision, demanded := s.pluginsModule().NavBadgeRevision()
	if !demanded {
		return nil
	}
	frame := strconv.AppendUint([]byte("event: b\ndata: "), revision, 10)
	return writeSSE(w, rc, append(frame, '\n', '\n'))
}

func (s *Server) idleProjectsModule() *idleprojects.Module {
	return s.idleProjects.get(func() *idleprojects.Module {
		if s.stateDB == nil {
			return nil
		}
		return idleprojects.New(idleprojects.Deps{Store: s.stateDB, Targets: s.idleProjectTargets})
	})
}

func (s *Server) idleProjectTargets() []idleprojects.Target {
	if s.registry == nil {
		return nil
	}
	var targets []idleprojects.Target
	for _, platform := range s.registry.Platforms() {
		runtime, _ := platform.(hostsvc.IdleProjectRuntime)
		if provider, ok := platform.(hostsvc.PlatformServiceProvider); ok {
			runtime = provider.HostServices().Idle
		}
		// The sweep derives candidates from the compact local projection, so a
		// runtime without one (e.g. an unowned transport under test) is never
		// a culling target.
		if _, projected := platform.(platforms.SidebarReader); runtime == nil || !projected {
			continue
		}
		targets = append(targets, idleprojects.Target{Platform: platform, Runtime: runtime})
	}
	return targets
}
