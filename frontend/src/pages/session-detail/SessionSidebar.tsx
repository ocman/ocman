import type React from 'react';
import { memo, useRef, useEffect, useState, useMemo } from 'react';
import type { Session } from '../../lib/api';
import { runningSidebarDrawers, useSidebarDrawers } from './useSidebarDrawers';
import { SidebarDrawers } from './SidebarDrawers';
import { Resizer } from '../../components/Resizer';
import { SIDEBAR_DEFAULT_WIDTH, SIDEBAR_MAX_WIDTH, SIDEBAR_MIN_WIDTH, useUiStore } from '../../lib/uiStore';
import { SkeletonLines } from '../../components/Skeleton';
import { PageState } from '../../components/PageState';
import type { RecentSessionsLoad } from './useSidebarSessions';
import { SidebarEmptyState } from './SidebarEmptyState';
import { setVisibleSidebarSessions } from '../../lib/sidebarHelpers';
import { nestSessions } from '../../lib/nestSessions';
import { useDraftSessionIds } from '../../lib/composerDraft';
import { SidebarSessionRow } from './SidebarSessionRow';
import { SidebarSessionPreviewGroup } from './SidebarSessionPreview';
import { useSidebarReorder } from './useSidebarReorder';
import { SidebarHeader } from './SidebarHeader';
import { useSessionListFilters } from '../../lib/useSessionListFilters';
import { hiddenSessionOrigins, SESSION_FILTER_DEFAULTS } from '../../lib/sessionListFilters';
import { useSidebarProjectFilter } from './useSidebarProjectFilter';
import { TmuxClientPopover } from '../../components/TmuxClientPopover';
import type { TmuxState } from '../../lib/useTmux';
import type { GitInfo } from '../../lib/api';
import { checkoutKey } from '../../lib/projectIdentity';
import { countRender } from '../../lib/perfMonitor';
import { remoteLog } from '../../lib/remoteLog';
import { SidebarConversationDrafts } from './SidebarConversationDrafts';
import { useStableDraftSidebar } from './useStableDraftSidebar';
import { useNavigate } from 'react-router-dom';
import type { ConversationDraft } from '../../lib/newConversationDrafts';
import { useSidebarDraftGroups } from './useSidebarDraftGroups';
import { useIsPhone } from '../../lib/useIsPhone';
import { useSyncRef } from '../../lib/useSyncRef';
import { InlineAlert } from '../../components/InlineAlert';
import { sessionAttentionKey } from '../../lib/sessionAttention';
import { sidebarMainSections } from './sidebarMainSections';
import { SidebarMachines } from './SidebarMachines';

export interface SidebarProjectGroup {
  key?: string;
  directory: string;
  sessions: Session[];
  drafts?: ConversationDraft[];
  /**
   * Owning host, carried at group level so a remote project still shows
   * its host badge when it has no sessions in the poll window (e.g. the
   * remote is offline). Empty/'local' for the local machine.
   */
  remoteId?: string;
  remoteName?: string;
  /** Compound platform id (r-<remoteId>:<base>) for remote projects. */
  platform?: string;
}

export interface SessionSidebarProps {
  /** Currently active session id from the URL. */
  activeId: string | undefined;
  /** False while the phone drawer is closed; pauses the machine usage poll. */
  visible?: boolean;
  filterButtonRef?: React.Ref<HTMLButtonElement>;
  activePlatform?: string;
  sidebarWidth: number;
  showArchivedRecent: boolean;
  setShowArchivedRecent: (updater: (current: boolean) => boolean) => void;
  recentSessionsLoad: RecentSessionsLoad;
  onRetrySessions: () => void;
  recentSessions: Session[];
  sidebarProjectGroups: SidebarProjectGroup[];
  archivingSessionIds: Set<string>;
  archiveError?: string | null;
  siblingGitInfos: Record<string, GitInfo>;
  activeDisplayStatus: Session['status'];
  debugMode: boolean;
  pendingTmuxSession: string | null;
  pickerPos: { top: number; left: number } | null;
  pickerRef: React.RefObject<HTMLDivElement | null>;
  tmux: TmuxState;
  onNavigateToSession: (id: string, platform?: string) => void;
  onArchiveSession: (e: React.MouseEvent, session: Session) => void;
  onPinSession: (e: React.MouseEvent, session: Session) => void;
  onNewSession: () => void;
  onClientSelect: (tty: string) => void;
}

export const SessionSidebar = memo(function SessionSidebar({
  activeId,
  visible = true,
  filterButtonRef,
  activePlatform,
  sidebarWidth,
  showArchivedRecent,
  setShowArchivedRecent,
  recentSessionsLoad,
  onRetrySessions,
  recentSessions: allRecentSessions,
  sidebarProjectGroups: allProjectGroups,
  archivingSessionIds,
  archiveError,
  siblingGitInfos,
  activeDisplayStatus,
  debugMode,
  pendingTmuxSession,
  pickerPos,
  pickerRef,
  tmux,
  onNavigateToSession,
  onArchiveSession,
  onPinSession,
  onNewSession,
  onClientSelect,
}: SessionSidebarProps) {
  countRender('SessionSidebar');
  const phone = useIsPhone();
  const sessionsReady = recentSessionsLoad === 'ready';
  const retryingSessions = recentSessionsLoad === 'retrying';
  const setSidebarWidth = useUiStore((s) => s.setSidebarWidth);
  const [searchQuery, setSearchQuery] = useState('');
  const navigate = useNavigate();
  const stableDrafts = useStableDraftSidebar(allRecentSessions, allProjectGroups, navigate, activeId, showArchivedRecent);
  const { groups: draftGroups, hasDrafts } = useSidebarDraftGroups(stableDrafts.groups, searchQuery);
  const { alwaysShowPrompts, setAlwaysShowPrompts, showChildren, setShowChildren } = useSessionListFilters();
  // The lists below are memoized by hand: the compiler cannot memoize a value
  // that is passed to more functions after another hook has run.
  const listFilters = useMemo(() => ({ ...SESSION_FILTER_DEFAULTS, alwaysShowPrompts, showArchived: showArchivedRecent, showChildren }),
    [alwaysShowPrompts, showArchivedRecent, showChildren]);
  const { recentSessions, sidebarProjectGroups, projects, projectFilter, setProjectFilter } = useSidebarProjectFilter(stableDrafts.recent, draftGroups, alwaysShowPrompts);
  const preparedDrafts = sidebarProjectGroups.flatMap((group) => group.drafts ?? []);
  const sidebarListRef = useRef<HTMLDivElement>(null);
  useSidebarReorder(sidebarListRef);
  const draftSessionIds = useDraftSessionIds();
  // Keep ancestry even when a parent is filtered out or in another section.
  const sessionDepths = new Map(nestSessions([...stableDrafts.recent, ...stableDrafts.groups.flatMap(group => group.sessions)])
    .map(({ session, depth }) => [sessionAttentionKey(session), depth]));
  // Sessions hidden by the Factory/routine/plugin filters, including descendants.
  const hiddenSessions = useMemo(() => hiddenSessionOrigins(
    [...recentSessions, ...sidebarProjectGroups.flatMap((group) => group.sessions)], listFilters,
  ), [recentSessions, sidebarProjectGroups, listFilters]);
  // Reveal the selection on navigation or initial load. Live activity must
  // not repeatedly pull the user away from a manually scrolled position.
  useEffect(() => {
    if (!activeId || !sessionsReady) return;
    const container = sidebarListRef.current;
    if (!container) return;
    const raf = requestAnimationFrame(() => {
      const active = container.querySelector('[aria-selected="true"]') as HTMLElement | null;
      if (!active) return;
      const cTop = container.scrollTop;
      const cBot = cTop + container.clientHeight;
      const aTop = active.offsetTop;
      const aBot = aTop + active.offsetHeight;
      if (aTop < cTop || aBot > cBot) {
        active.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
      }
    });
    return () => cancelAnimationFrame(raf);
  }, [activeId, activePlatform, sessionsReady]);
  // Keep refs so row callbacks stay stable across 300ms sidebar updates and
  // session switches, preserving React.memo on SidebarSessionRow. Assigning them
  // during render would stop the React Compiler from compiling this component.
  const allRecentSessionsRef = useSyncRef(allRecentSessions);
  const activeIdRef = useSyncRef(activeId);
  const debugModeRef = useSyncRef(debugMode);
  // Destructured so callbacks depend on these, not on the whole object, which
  // changes with every sidebar update.
  const { open: openDraft, discard: discardDraft, ids: draftIds } = stableDrafts;
  // Share live status, archive and navigation across every session view.
  const navigateRow = (id: string, platform?: string) => {
    if (debugModeRef.current) {
      remoteLog.info('[ocman:nav] sidebar navigate', {
        from: activeIdRef.current,
        to: id,
        at: performance.now(),
      });
    }
    if (openDraft(id)) return;
    if (allRecentSessionsRef.current.some((row) => row.id === id && row.platform !== platform)) onNavigateToSession(id, platform);
    else onNavigateToSession(id);
  };
  const archiveRow = (event: React.MouseEvent, session: Session) => {
    event.stopPropagation();
    if (!discardDraft(session.id)) onArchiveSession(event, session);
  };
  const pinRow = (event: React.MouseEvent, session: Session) => {
    event.stopPropagation();
    if (!draftIds.has(session.id)) onPinSession(event, session);
  };
  const renderRow = (sib: Session, depth: number) => phone && archivingSessionIds.has(sib.id) ? null : (
    <SidebarSessionRow
      key={sib.id}
      session={sib}
      depth={Math.max(depth, sessionDepths.get(sessionAttentionKey(sib)) ?? 0)}
      active={sib.id === activeId && (!activePlatform || sib.platform === activePlatform)}
      activeDisplayStatus={stableDrafts.ids.has(sib.id) || sib.id !== activeId ? sib.status : activeDisplayStatus}
      archiving={archivingSessionIds.has(sib.id) || stableDrafts.discarding.has(sib.id)}
      draft={draftSessionIds.has(sib.id) || stableDrafts.ids.has(sib.id)}
      syntheticDraft={stableDrafts.ids.has(sib.id)}
      gitInfo={siblingGitInfos[checkoutKey(sib.directory, sib.remoteId)] ?? siblingGitInfos[sib.directory]}
      onNavigateToSession={navigateRow}
      onArchiveSession={archiveRow}
      onPinSession={pinRow}
    />
  );

  const query = searchQuery.trim();
  const runningDrawers = useSidebarDrawers(
    [...recentSessions, ...sidebarProjectGroups.flatMap((group) => group.sessions)],
    query, siblingGitInfos, activeId, activePlatform, alwaysShowPrompts,
  );
  const mainListOptions = useMemo(() => ({
    recent: recentSessions, query, gitInfos: siblingGitInfos,
    filters: listFilters, hidden: hiddenSessions, drawerKeys: runningDrawers.keys, activeId, activePlatform,
  }), [recentSessions, query, siblingGitInfos, listFilters, hiddenSessions, runningDrawers.keys, activeId, activePlatform]);
  const { pinned: filteredPinnedSessions, flat: flatUnpinned } = useMemo(() => sidebarMainSections(mainListOptions), [mainListOptions]);
  let showEmptyState = sessionsReady && !hasDrafts && filteredPinnedSessions.length === 0 && flatUnpinned.length === 0;
  // Search and project scope can hide rows, but shouldn't turn matching nothing into a first-use state.
  if (showEmptyState && (query || projectFilter)) {
    const allSessions = [...stableDrafts.recent, ...stableDrafts.groups.flatMap((group) => group.sessions)];
    const allDrawers = runningSidebarDrawers(allSessions, '', siblingGitInfos, activeId, activePlatform, alwaysShowPrompts);
    const unfiltered = sidebarMainSections({
      ...mainListOptions, recent: stableDrafts.recent, query: '', hidden: hiddenSessionOrigins(allSessions, listFilters),
      drawerKeys: new Set(allDrawers.flatMap((drawer) => drawer.sessions.map(sessionAttentionKey))),
    });
    showEmptyState = unfiltered.pinned.length === 0 && unfiltered.flat.length === 0;
  }

  const sections = useMemo(() => [
    ...[filteredPinnedSessions, flatUnpinned].map((rows) => nestSessions(rows).map(({ session }) => session)),
    ...runningDrawers.sections,
  ], [filteredPinnedSessions, flatUnpinned, runningDrawers.sections]);

  // Publish what is on screen, in order, so archiving picks the next
  // session among the rows the user can actually see.
  useEffect(() => {
    const seen = new Set<string>();
    setVisibleSidebarSessions(sections
      .flat()
      .filter((session) => {
        const key = `${session.platform}\0${session.id}`;
        if (seen.has(key)) return false;
        seen.add(key);
        return true;
      }));
  }, [sections]);
  useEffect(() => () => { setVisibleSidebarSessions(null); }, []);

  const renderPinnedRows = (sessions: Session[]) =>
    nestSessions(sessions).map(({ session, depth }) => renderRow(session, depth));

  const renderFlatView = () => {
    const unpinned = flatUnpinned;
    return (
      <>
        {filteredPinnedSessions.length > 0 && (
          <div className="session-sidebar-flat-pinned">
            {renderPinnedRows(filteredPinnedSessions)}
          </div>
        )}
        {filteredPinnedSessions.length > 0 && (preparedDrafts.length > 0 || unpinned.length > 0) && (
          <div className="session-sidebar-flat-divider" data-testid="flat-pinned-divider" aria-hidden="true" />
        )}
        <SidebarConversationDrafts drafts={preparedDrafts} searchQuery={searchQuery} />
        {nestSessions(unpinned).map(({ session, depth }) => renderRow(session, depth))}
      </>
    );
  };

  return (
    <SidebarSessionPreviewGroup><div className="session-sidebar" data-testid="session-sidebar" style={{ width: sidebarWidth }}>
      <Resizer
        width={sidebarWidth}
        setWidth={setSidebarWidth}
        min={SIDEBAR_MIN_WIDTH}
        max={SIDEBAR_MAX_WIDTH}
        defaultWidth={SIDEBAR_DEFAULT_WIDTH}
        ariaLabel="Resize sidebar"
      />
      <SidebarHeader
        filterButtonRef={filterButtonRef}
        projects={projects}
        projectFilter={projectFilter}
        setProjectFilter={setProjectFilter}
        searchQuery={searchQuery}
        setSearchQuery={setSearchQuery}
        showArchivedRecent={showArchivedRecent}
        setShowArchivedRecent={setShowArchivedRecent}
        showChildren={showChildren}
        setShowChildren={setShowChildren}
        alwaysShowPrompts={alwaysShowPrompts}
        setAlwaysShowPrompts={setAlwaysShowPrompts}
        onNewSession={showEmptyState ? undefined : onNewSession}
      />
      {archiveError && <InlineAlert>{archiveError}</InlineAlert>}
      {stableDrafts.discardError && <InlineAlert onRetry={stableDrafts.retryDiscard}>{stableDrafts.discardError}</InlineAlert>}
      {pendingTmuxSession && pickerPos && (
        <TmuxClientPopover pickerRef={pickerRef} pos={pickerPos} clients={tmux.clients} onSelect={onClientSelect} />
      )}
      <div className="session-sidebar-list" ref={sidebarListRef}>
        {(recentSessionsLoad === 'failed' || retryingSessions) && (
          <PageState error compact title="Could not load sessions" onRetry={onRetrySessions} retrying={retryingSessions}
            description={retryingSessions ? 'Trying again…' : 'Check your connection, then try again.'} />
        )}
        {recentSessionsLoad === 'loading' ? (
          <SkeletonLines rows={10} label="Loading sessions" />
        ) : showEmptyState ? (
          <SidebarEmptyState hasSessions={stableDrafts.recent.length > 0 || runningDrawers.drawers.length > 0} onNewSession={onNewSession} />
        ) : (
          renderFlatView()
        )}
      </div>
      {recentSessionsLoad !== 'loading' && <SidebarDrawers drawers={runningDrawers.drawers} expanded={runningDrawers.expanded}
        onToggle={runningDrawers.toggle} renderRow={renderRow} />}
      <SidebarMachines visible={visible} />
    </div></SidebarSessionPreviewGroup>
  );
});
