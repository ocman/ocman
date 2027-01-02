package worktreecleanup

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ocman/ocman/internal/db"
	"github.com/ocman/ocman/internal/git"
	"github.com/ocman/ocman/internal/hostsvc"
	"github.com/ocman/ocman/internal/module"
	"github.com/ocman/ocman/internal/platforms"
	"github.com/ocman/ocman/internal/state"
	log "github.com/sirupsen/logrus"
)

type session struct {
	db.Session
	key   state.Key // archive and activity namespace
	route string    // connection identity (compound for remotes)
}

func within(root, path string) bool {
	if path == "" || root == "" {
		return false
	}
	path, root = filepath.Clean(path), filepath.Clean(root)
	return path == root || strings.HasPrefix(path, root+string(filepath.Separator))
}

const importPending = "initial_import_pending"

type inventoryBlocker struct {
	platformID, reason string
}

// inventory fails an entire owner closed if any of its sessions cannot be read.
// A disconnected remote never falls back to local paths.
func (m *Module) inventory(ctx context.Context) (map[string][]session, map[string][]inventoryBlocker) {
	return m.inventoryOf(ctx, "", nil)
}

// inventoryOf reads only the named owner's sessions; empty reads every owner's.
// uses narrows the result to directories it accepts, and nil keeps them all.
func (m *Module) inventoryOf(ctx context.Context, only string, uses func(directory string) bool) (map[string][]session, map[string][]inventoryBlocker) {
	owners, failed := map[string][]session{}, map[string][]inventoryBlocker{}
	for _, entry := range m.d.Entries() {
		p, id := entry.Platform, string(entry.Key)
		remote, _ := platforms.SplitPlatformID(id)
		owner := state.NormalizeRemoteID(remote)
		if only != "" && owner != only {
			continue
		}
		if m.d.Ready != nil && !m.d.Ready(id) {
			failed[owner] = append(failed[owner], inventoryBlocker{id, importPending})
			continue
		}
		if m.d.Stored != nil && remote == "" {
			continue
		}
		readCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		var rows []db.Session
		var err error
		if reader, ok := p.(platforms.WorktreeSessionReader); ok {
			rows, err = reader.WorktreeSessions(readCtx)
		} else {
			rows, err = p.Sessions(readCtx, "", 0)
		}
		cancel()
		if err != nil {
			failed[owner] = append(failed[owner], inventoryBlocker{id, inventoryReadReason(err)})
			continue
		}
		for _, row := range rows {
			if uses != nil && !uses(row.Directory) {
				continue
			}
			owners[owner] = append(owners[owner], session{Session: row, key: state.Key{Platform: string(p.ID()), SessionID: row.ID}, route: id})
		}
	}
	const local = state.LocalRemoteID
	if m.d.Stored != nil && (only == "" || only == local) && len(failed[local]) == 0 {
		readCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		connected := func(route string) bool { return m.adapter(route) != nil }
		var rows []StoredSession
		var err error
		if uses == nil {
			rows, err = m.d.Stored.Read(readCtx, connected)
		} else {
			rows, err = m.d.Stored.ReadIn(readCtx, connected, uses)
		}
		if err != nil {
			failed[local] = append(failed[local], inventoryBlocker{"history", inventoryReadReason(err)})
			return owners, failed
		}
		for _, row := range rows {
			owners[local] = append(owners[local], session{Session: row.Session, key: state.Key{Platform: row.Platform, SessionID: row.ID}, route: row.Route})
		}
	}
	return owners, failed
}

// adapter returns the platform registered under a routing key, or nil.
func (m *Module) adapter(route string) platforms.Platform {
	for _, entry := range m.d.Entries() {
		if string(entry.Key) == route {
			return entry.Platform
		}
	}
	return nil
}

type archiveIndex map[state.Key]state.ArchivedSession

func indexArchives(rows []state.ArchivedSession, err error) (archiveIndex, error) {
	if err != nil {
		return nil, err
	}
	out := make(archiveIndex, len(rows))
	for _, row := range rows {
		out[row.Key] = row
	}
	return out, nil
}

// currentArchives reads the archive state of one checkout's sessions. Parents
// that can pass on eligibility share the checkout, so they are included.
func (m *Module) currentArchives(ctx context.Context, rows []session) (archiveIndex, error) {
	keys := make([]state.Key, len(rows))
	for i, s := range rows {
		keys[i] = s.key
	}
	return indexArchives(m.d.Store.ArchivedSessionRecordsFor(ctx, keys))
}

type parentKey struct{ route, id, directory string }

func indexParents(rows []session) map[parentKey]session {
	out := make(map[parentKey]session, len(rows))
	for _, s := range rows {
		key := parentKey{s.route, s.ID, s.Directory}
		if _, ok := out[key]; !ok {
			out[key] = s
		}
	}
	return out
}

func archiveFor(s session, parents map[parentKey]session, archives archiveIndex) (state.ArchivedSession, bool) {
	visited := map[state.Key]bool{}
	for !visited[s.key] {
		visited[s.key] = true
		if a, ok := archives[s.key]; ok {
			return a, a.SnoozedUntil == 0
		}
		// Only native descendants inherit archive eligibility, never an
		// unrelated application worktree link or a parent in another checkout.
		if s.ParentID == "" || !s.SourceChild {
			break
		}
		parent, found := parents[parentKey{s.route, s.ParentID, s.Directory}]
		if !found {
			break
		}
		s = parent
	}
	return state.ArchivedSession{}, false
}

// eligible requires every session in the checkout or a nested directory to
// be archived and quiet. A single unarchived sibling retains the whole tree.
// Pass observe only with current archives under the maintenance lease.
func (m *Module) eligible(ctx context.Context, owner, path string, rows []session, archives archiveIndex, activity activityFunc) ([]hostsvc.WorktreeSessionCheck, error) {
	directoryAt, err := m.directoryActivity(ctx, owner, path)
	if err != nil {
		return nil, err
	}
	if directoryAt+retention.Milliseconds() > m.now().UnixMilli() {
		return nil, cleanupError("directory_grace_period", fmt.Errorf("checkout is within its seven-day activity grace period"))
	}
	parents := indexParents(rows)
	var checks []hostsvc.WorktreeSessionCheck
	for _, s := range rows {
		if !within(path, s.Directory) {
			continue
		}
		a, ok := archiveFor(s, parents, archives)
		if !ok {
			return nil, cleanupError("session_not_archived", fmt.Errorf("session %s is not archived", s.ID))
		}
		at, err := activity(ctx, s.key, activityStamp(s.Session), a.TimeUpdated)
		if err != nil {
			return nil, err
		}
		if max(a.ArchivedAt, at)+retention.Milliseconds() > m.now().UnixMilli() {
			return nil, cleanupError("session_grace_period", fmt.Errorf("session %s is within its seven-day grace period", s.ID))
		}
		queued, err := m.hasQueuedWork(ctx, s)
		if err != nil {
			return nil, err
		}
		if queued || !finished(s.Session) {
			return nil, cleanupError("session_pending_work", fmt.Errorf("session %s still has active or pending work", s.ID))
		}
		_, base := platforms.SplitPlatformID(s.route)
		checks = append(checks, hostsvc.WorktreeSessionCheck{Platform: base, SessionID: s.ID, TimeUpdated: activityStamp(s.Session)})
	}
	if len(checks) == 0 {
		return nil, cleanupError("no_owning_sessions", fmt.Errorf("no owning sessions"))
	}
	return checks, nil
}

func (m *Module) hasQueuedWork(ctx context.Context, s session) (bool, error) {
	count, err := m.d.Store.CountQueuedMessages(ctx, s.key.Platform, s.ID)
	if count != 0 || err != nil || s.route == s.key.Platform {
		return count != 0, err
	}
	count, err = m.d.Store.CountQueuedMessages(ctx, s.route, s.ID)
	return count != 0, err
}

func settled(s db.Session) bool {
	return (s.Status == db.StatusDone || s.Status == db.StatusError || s.Status == db.StatusInterrupted) &&
		!s.PendingPermission && !s.PendingQuestion && s.BackgroundTaskCount == 0 && s.BackgroundServiceCount == 0 && !s.Stale
}

// finished is settled for an archived session. A turn that ended normally leaves
// its session waiting for a next message, which archiving rules out. Only an
// unanswered prompt is still pending work.
func finished(s db.Session) bool {
	if s.Status == db.StatusWaiting {
		s.Status = db.StatusDone
	}
	return settled(s)
}

func activityStamp(s db.Session) int64 {
	return max(s.TimeUpdated, s.LastMessageAt, s.LastUserPromptAt, s.LastTurnCompletedAt, s.LastHaltAt)
}

// maxRemovalAttempts bounds one sweep. Each attempt holds the fence that work on
// its checkout waits on, so a backlog is spread over later sweeps. Checkouts that
// fail the owner's early check use no attempt. Targets come in random order, so the
// ones that still keep failing cannot always be first.
const maxRemovalAttempts = 25

var errRemovalLimit = cleanupError("removal_limit", errors.New("this sweep reached its removal limit"))

func (m *Module) Sweep(ctx context.Context) error {
	_, err := m.sweep(ctx)
	return err
}

// sweep reports whether local checkouts should be retried soon.
func (m *Module) sweep(ctx context.Context) (deferred bool, err error) {
	if m.d.Store == nil {
		return false, nil
	}
	report := newSweepReport()
	defer func() { report.finish(err) }()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	_ = module.ReportProgress(ctx, module.Progress{Phase: "Reading session inventories"})
	owners, failed := m.inventory(ctx)
	for _, blocker := range failed[state.LocalRemoteID] {
		deferred = deferred || blocker.reason == importPending
	}
	targets, unavailable := m.sweepTargets(owners, failed, report.log)
	total := int64(len(targets))
	report.targets, report.counts["unavailable-owners"] = total, unavailable
	progress := module.Progress{Phase: "Checking checkout safety", Total: &total, Unit: "checkouts", Counters: report.counts}
	_ = module.ReportProgress(ctx, progress)
	if len(targets) == 0 {
		return deferred, ctx.Err()
	}
	archives, err := indexArchives(m.d.Store.ArchivedSessionRecords(ctx))
	if err != nil {
		return deferred, fmt.Errorf("reading archived sessions: %w", err)
	}
	attempts, listed := maxRemovalAttempts, map[projectKey]map[string]git.Worktree{}
	var busy error
	for _, target := range targets {
		if ctx.Err() != nil {
			return deferred, ctx.Err()
		}
		// Most checkouts were removed by an earlier sweep, so look for those before
		// reading more. The archives come first, because listing a project's worktrees
		// starts Git or asks another machine.
		removed := false
		var err error
		gone := m.archivedLongAgo(target.rows, archives) && isGone(ctx, target, listed)
		if !gone {
			// Reject most of the others without blocking archive and session mutations.
			// The snapshot only rules checkouts out and records nothing: clean
			// repeats every check with current archives under the maintenance lease.
			_, err = m.eligible(ctx, target.owner, target.path, target.rows, archives, m.observed)
			gone = (err == nil || errors.Is(err, errUnobserved)) && isGone(ctx, target, listed)
		}
		if gone {
			err = nil // removed already; retain recovery receipt
		} else if err == nil && attempts == 0 {
			err = errRemovalLimit
		} else if err == nil || errors.Is(err, errUnobserved) {
			// Checked before the lease, so waiting for a task pauses no session
			// work and uses no attempt.
			if target.owner == state.LocalRemoteID && busy == nil && m.d.Idle != nil {
				busy = m.d.Idle(ctx)
				deferred = deferred || busy != nil
			}
			worktree, exists := worktreesOf(ctx, target, listed)[filepath.Clean(target.path)]
			switch {
			case target.owner == state.LocalRemoteID && busy != nil:
				err = cleanupError("owner_busy", busy)
			case err == nil && exists:
				err = preflight(ctx, target, worktree)
			default: // clean records the unrecorded activity, or reports the missing list
				err = nil
			}
			if err == nil {
				removed, err = m.clean(ctx, target.host, target.maintenance, target.owner, target.path, target.rows, &attempts)
			}
		}
		report.checkout(target.owner, target.path, removed, err)
		progress.Completed = report.checked
		_ = module.ReportProgress(ctx, progress)
	}
	return deferred, ctx.Err()
}

type projectKey struct{ owner, project string }

// worktreesOf returns the worktrees of a checkout's project by path. It lists each
// project once per sweep, so checkouts removed long ago cost no further reads. Nil
// means the list could not be read, and then clean decides.
func worktreesOf(ctx context.Context, target sweepTarget, listed map[projectKey]map[string]git.Worktree) map[string]git.Worktree {
	key := projectKey{target.owner, state.ProjectRootForDirectory(target.path)}
	worktrees, ok := listed[key]
	if !ok {
		if entries, err := target.host.ListWorktrees(ctx, key.project); err == nil {
			worktrees = make(map[string]git.Worktree, len(entries))
			for _, entry := range entries {
				worktrees[filepath.Clean(entry.Path)] = entry
			}
		}
		listed[key] = worktrees
	}
	return worktrees
}

// isGone reports whether Git no longer lists a checkout.
func isGone(ctx context.Context, target sweepTarget, listed map[projectKey]map[string]git.Worktree) bool {
	worktrees := worktreesOf(ctx, target, listed)
	_, exists := worktrees[filepath.Clean(target.path)]
	return worktrees != nil && !exists
}

// archivedLongAgo reports whether the archives alone leave a checkout removable.
func (m *Module) archivedLongAgo(rows []session, archives archiveIndex) bool {
	parents := indexParents(rows)
	return !slices.ContainsFunc(rows, func(s session) bool {
		a, ok := archiveFor(s, parents, archives)
		return !ok || a.ArchivedAt+retention.Milliseconds() > m.now().UnixMilli()
	})
}

// preflight rules out a checkout that the owner would refuse anyway, before its
// removal pauses work or uses an attempt. It never allows a removal: the owner
// repeats these checks under the lease. An owner that cannot answer is left to clean.
func preflight(ctx context.Context, target sweepTarget, worktree git.Worktree) error {
	checkpoint, err := checkpointOf(target.path, worktree)
	if err != nil {
		return err
	}
	host, ok := target.host.(hostsvc.WorktreePreflight)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return ownerCheckError(host.PreflightCleanup(ctx, checkpoint))
}

func checkpointOf(path string, worktree git.Worktree) (hostsvc.WorktreeCheckpoint, error) {
	if worktree.Main || worktree.Bare || worktree.Locked || worktree.Branch == "" || worktree.Head == "" {
		return hostsvc.WorktreeCheckpoint{}, cleanupError("unsafe_worktree_identity", fmt.Errorf("unsafe worktree identity"))
	}
	return hostsvc.WorktreeCheckpoint{Project: state.ProjectRootForDirectory(path), Path: path, Branch: worktree.Branch, Head: worktree.Head}, nil
}

// ownerCheckError names uncommitted changes apart, because only the user can
// resolve those. A remote owner's refusal arrives as plain text and isn't recognized.
func ownerCheckError(err error) error {
	if err == nil {
		return nil
	}
	var refusal *git.WorktreeRefusal
	if errors.As(err, &refusal) && refusal.Guard == git.GuardDirty {
		return cleanupError("uncommitted_changes", err)
	}
	return cleanupError("owner_check_failed", err)
}

type sweepTarget struct {
	owner, path string
	rows        []session // only those in the checkout, in inventory order
	host        hostsvc.Host
	maintenance hostsvc.WorktreeMaintenance
}

func (m *Module) sweepTargets(owners map[string][]session, failed map[string][]inventoryBlocker, entry *log.Entry) ([]sweepTarget, int64) {
	var targets []sweepTarget
	var unavailable int64
	for owner, blockers := range failed {
		unavailable++
		unavailableOwner(entry, owner, "inventory_unavailable")
		for _, blocker := range blockers {
			logInventoryBlocker(entry, owner, blocker)
		}
	}
	for owner, rows := range owners {
		if len(failed[owner]) != 0 {
			continue
		}
		host, ok := m.d.Router().LookupRemote(owner)
		if !ok {
			unavailable++
			unavailableOwner(entry, owner, "owner_disconnected")
			continue
		}
		maintenance, ok := host.(hostsvc.WorktreeMaintenance)
		if !ok {
			unavailable++
			unavailableOwner(entry, owner, "cleanup_unsupported")
			continue
		}
		paths := map[string][]session{}
		for _, s := range rows {
			// The owning host performs the authoritative filesystem validation.
			if path := managedCheckout(s.Directory); path != "" {
				paths[path] = nil
			}
		}
		// Match on every ancestor, so nested and uncleaned directories group
		// exactly as within would.
		for _, s := range rows {
			if s.Directory == "" {
				continue
			}
			for dir := filepath.Clean(s.Directory); ; dir = filepath.Dir(dir) {
				if _, ok := paths[dir]; ok {
					paths[dir] = append(paths[dir], s)
				}
				if dir == filepath.Dir(dir) {
					break
				}
			}
		}
		for path, rows := range paths {
			targets = append(targets, sweepTarget{owner: owner, path: path, rows: rows, host: host, maintenance: maintenance})
		}
	}
	return targets, unavailable
}

func managedCheckout(dir string) string {
	project := state.ProjectRootForDirectory(dir)
	if project == dir {
		return ""
	}
	parent := filepath.Dir(git.WorktreePathFor(project, "placeholder"))
	rel, err := filepath.Rel(parent, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.Join(parent, strings.Split(rel, string(filepath.Separator))[0])
}

func sessionIDs(rows []session) []string {
	ids := make([]string, len(rows))
	for i, s := range rows {
		ids[i] = s.ID
	}
	return ids
}

// clean repeats every check under the fence, then removes the checkout. attempts
// is the sweep's remaining removals.
func (m *Module) clean(ctx context.Context, host hostsvc.Host, maintenance hostsvc.WorktreeMaintenance, owner, path string, rows []session, attempts *int) (bool, error) {
	if owner == state.LocalRemoteID {
		if _, err := m.d.Native.read(ctx, m.d.Entries(), m.now(), nativeRefresh); err != nil {
			return false, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	ctx, release := m.d.Store.WorktreeMaintenance(ctx, state.DirectoryScope(owner, path, sessionIDs(rows)...))
	defer release()
	archives, err := m.currentArchives(ctx, rows)
	if err != nil {
		return false, err
	}
	checks, err := m.eligible(ctx, owner, path, rows, archives, m.observe)
	if err != nil {
		return false, err
	}
	// Checked here too: a checkout whose activity was only now recorded gets past
	// the check in Sweep.
	if *attempts == 0 {
		return false, errRemovalLimit
	}
	project := state.ProjectRootForDirectory(path)
	entries, err := host.ListWorktrees(ctx, project)
	if err != nil {
		return false, cleanupError("worktree_inventory_failed", err)
	}
	var target *git.Worktree
	for i := range entries {
		if filepath.Clean(entries[i].Path) == filepath.Clean(path) {
			target = &entries[i]
			break
		}
	}
	if target == nil {
		return false, nil
	} // removed already; retain recovery receipt
	checkpoint, err := checkpointOf(path, *target)
	if err != nil {
		return false, err
	}
	if err := m.remember(ctx, owner, checkpoint); err != nil {
		return false, cleanupError("receipt_write_failed", err)
	}
	*attempts--
	err = maintenance.CleanupWorktree(ctx, hostsvc.CleanupWorktreeRequest{WorktreeCheckpoint: checkpoint, Sessions: checks})
	reason := ""
	if err != nil {
		reason = err.Error()
	}
	// A durable pre-removal receipt is already present. Keep it even if
	// acknowledgement fails or cancellation arrives just after Git succeeds.
	if saveErr := m.outcome(ctx, owner, path, reason, err == nil); saveErr != nil {
		return err == nil, cleanupError("receipt_write_failed", saveErr)
	}
	if errors.Is(err, platforms.ErrUnsupported) || errors.Is(err, platforms.ErrRemoteOffline) {
		// These failures prove the owner never admitted removal. Do not
		// make an older owner require an equally unsupported restore RPC.
		if forgetErr := m.forget(ctx, owner, path); forgetErr != nil {
			return false, cleanupError("receipt_write_failed", forgetErr)
		}
	}
	if err != nil {
		return false, ownerCheckError(err)
	}
	return true, nil
}
