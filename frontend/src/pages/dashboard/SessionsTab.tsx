import { useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import type { Session } from '../../lib/api';
import { cleanTitle, fuzzyMatch } from '../../lib/format';
import { usePageTitle } from '../../lib/headerContext';
import { SessionTable } from '../../components/SessionTable';
import { TimeRangeControl } from '../../components/TimeRangeControl';
import { InlineAlert } from '../../components/InlineAlert';
import { PageState } from '../../components/PageState';
import { Button } from '../../components/Control';
import { matchesScope } from '../../lib/projectTree';
import { useUiStore } from '../../lib/uiStore';
import { useDashboard as useDashboardCtx } from './context';
import { DashboardToolbar } from './DashboardToolbar';
import { SessionRangeFilters } from '../../components/SessionRangeFilters';
import { useIsPhone } from '../../lib/useIsPhone';
import styles from './SessionsTab.module.css';
import { PhoneSessionsToolbar } from './PhoneSessionsToolbar';
import { SessionFilterControls } from '../../components/SessionFilterControls';
import { useSessionListFilters } from '../../lib/useSessionListFilters';
import { useSessionFilterPreference } from '../../lib/useSessionFilterPreference';
import { SESSION_FILTER_DEFAULTS, SESSION_FILTER_FIELDS, hasCreatorLink, hiddenSessionOrigins, matchesSessionListFilters } from '../../lib/sessionListFilters';
import { hasPendingPrompt } from '../../lib/sessionVisibility';
import { useProjectIdentityIndex } from '../../lib/useProjectIdentityIndex';
import { useSessionAccounting } from '../../lib/useSessionAccounting';
import { usePaletteContentSearch, type SessionMatch } from '../../components/paletteSessionSearch';

const originFields = ['showFactory', 'showRoutines', 'showPlugins'] as const;

function contentMatchToSession(match: SessionMatch): Session {
  return {
    id: match.id,
    platform: '',
    projectId: '',
    title: match.title,
    directory: match.directory,
    timeCreated: match.timeCreated ?? 0,
    timeUpdated: match.timeUpdated,
    summaryAdditions: null,
    summaryDeletions: null,
    summaryFiles: null,
    shareUrl: null,
    messageCount: 0,
    durationMs: 0,
    activeDurationMs: 0,
    totalInputTokens: 0,
    totalOutputTokens: 0,
    totalCost: 0,
    status: 'done',
    liveConnection: false,
    pendingPermission: false,
    pendingQuestion: false,
    archived: false,
    seen: true,
    pinned: false,
    pinnedAt: 0,
    seenTimeUpdated: match.timeUpdated,
    unreadCount: 0,
  };
}

export function SessionsTab() {
  usePageTitle('Sessions');
  const { sessions: compactSessions, projects, sessionsLoading, sessionsError, sessionsFetching, sessionsRefreshError,
    hasSessionsOutsideRange, loadSessions, timeRange, setTimeRange, showArchived, setShowArchived, dirScope, setDirScope } = useDashboardCtx();
  const [, setSearchParams] = useSearchParams();
  const openProjectSessionPalette = useUiStore((s) => s.openProjectSessionPalette);
  const [search, setSearch] = useState('');
  const { sessions, pendingKeys: activityPendingKeys, ...activityQ } = useSessionAccounting(compactSessions, { sinceHours: timeRange > 0 ? timeRange : undefined });
  const phone = useIsPhone();
  const { alwaysShowPrompts, setAlwaysShowPrompts, showChildren, setShowChildren, showFactory, setShowFactory,
    showRoutines, setShowRoutines, showPlugins, setShowPlugins, showSnoozed, setShowSnoozed } = useSessionListFilters();
  const [archivedPreference, setArchivedPreference] = useSessionFilterPreference('archived', SESSION_FILTER_DEFAULTS.showArchived);
  const filters = { alwaysShowPrompts, showArchived: showArchived || archivedPreference, showSnoozed, showChildren, showFactory, showRoutines, showPlugins };
  const phoneFiltersActive = SESSION_FILTER_FIELDS.some(([key]) => filters[key] !== SESSION_FILTER_DEFAULTS[key]);
  const preferenceSetters = {
    alwaysShowPrompts: setAlwaysShowPrompts, showArchived: setArchivedPreference,
    showSnoozed: setShowSnoozed, showChildren: setShowChildren, showFactory: setShowFactory,
    showRoutines: setShowRoutines, showPlugins: setShowPlugins,
  };

  const q = search.trim();
  const includeArchived = phone ? filters.showArchived : showArchived;
  const { matches: contentMatches, status: contentSearchStatus } = usePaletteContentSearch(!!q, search, filters.showPlugins, {
    directory: dirScope || undefined,
    excludeArchived: !includeArchived,
    excludeSnoozed: !(phone && showSnoozed),
    excludeFactory: !filters.showFactory,
    excludeRoutines: !filters.showRoutines,
    excludeChildren: phone && !showChildren,
  });
  const snippets = new Map<string, string>();
  for (const match of contentMatches) {
    if (match.snippet) snippets.set(match.id, match.snippet);
  }
  const contentMatchIds = new Set(contentMatches.map((match) => match.id));
  const hidden = hiddenSessionOrigins(sessions, filters);
  const identity = useProjectIdentityIndex(projects, sessions, !!dirScope);
  const loadedIds = new Set(sessions.map((s) => s.id));
  const matchedLoadedSessions = sessions
    .filter((s) => matchesScope(identity(s.directory, s.remoteId).directory, dirScope) || !q && phone && alwaysShowPrompts && hasPendingPrompt(s))
    .filter((s) => {
      if (!q) return !phone || matchesSessionListFilters(s, filters, hidden);
      // Pins and pending prompts can stay visible while browsing, but aren't search matches.
      if (hidden.has(`${s.platform}\0${s.id}`)) return false;
      if (s.snoozedUntil ? !(phone && showSnoozed) : s.archived && !includeArchived) return false;
      if (phone && !showChildren && (s.parentId || hasCreatorLink(s))) return false;
      return fuzzyMatch(q, `${cleanTitle(s.title)} ${s.directory}`) || contentMatchIds.has(s.id);
    });
  const extraContentSessions: Session[] = [];
  const summaryOnlyIds = new Set<string>();
  if (q) {
    for (const match of contentMatches) {
      if (loadedIds.has(match.id)) continue;
      if (!matchesScope(identity(match.directory, undefined).directory, dirScope)) continue;
      extraContentSessions.push(contentMatchToSession(match));
      summaryOnlyIds.add(match.id);
    }
  }
  const filteredSessions = extraContentSessions.length > 0
    ? [...matchedLoadedSessions, ...extraContentSessions]
    : matchedLoadedSessions;

  const clearFilters = () => {
    setSearch('');
    const fields = phone ? SESSION_FILTER_FIELDS.map(([key]) => key) : originFields;
    for (const key of fields) {
      if (filters[key] !== SESSION_FILTER_DEFAULTS[key]) preferenceSetters[key](SESSION_FILTER_DEFAULTS[key]);
    }
    setSearchParams(params => {
      params.delete('dir');
      params.delete('a');
      params.set('t', '0');
      return params;
    }, { replace: true });
  };

  const emptyState = q || dirScope || hasSessionsOutsideRange || (phone ? phoneFiltersActive : showArchived)
    ? <PageState icon="bi-search" title="No matching sessions" description="Try changing your search or clearing your filters.">
        <Button type="button" onClick={clearFilters}>Clear filters</Button>
      </PageState>
    : sessions.length === 0
      ? <PageState icon="bi-chat-dots" title="No sessions yet" description="Choose a project to start your first session.">
          <Button type="button" variant="accent" onClick={() => openProjectSessionPalette()}>New session</Button>
        </PageState>
      : <PageState icon="bi-chat-dots" title="No active sessions" description="Use the filters to include sessions hidden from this list." />;

  return (
    <>
      {sessionsError && sessionsRefreshError && (
        <InlineAlert tone="warning" onRetry={loadSessions} retrying={sessionsFetching}>
          {sessionsError}
        </InlineAlert>
      )}
      {activityQ.error && (
        <InlineAlert onRetry={activityQ.retry} retrying={activityQ.retrying}>
          Could not load session activity: {activityQ.error}
        </InlineAlert>
      )}
      {phone ? <PhoneSessionsToolbar projects={projects} dirScope={dirScope} setDirScope={setDirScope}
        search={search} setSearch={setSearch} onNewSession={() => openProjectSessionPalette()}
        filtersActive={phoneFiltersActive}>
        <TimeRangeControl value={timeRange} onChange={setTimeRange} />
        <SessionFilterControls value={filters} onChange={(key, checked) => {
          preferenceSetters[key](checked);
          if (key === 'showArchived') setShowArchived(checked);
        }} />
      </PhoneSessionsToolbar> : <><DashboardToolbar
        projects={projects}
        dirScope={dirScope}
        setDirScope={setDirScope}
        search={search}
        setSearch={setSearch}
        searchLabel="Search sessions"
        actionIcon="bi-plus-lg"
        actionLabel="New session"
        actionTitle="Create a new OpenCode session in a known project"
        onAction={() => openProjectSessionPalette()}
      />
        <div className={styles.filters}>
          <SessionRangeFilters label="Session filters" timeRange={timeRange} onTimeRangeChange={setTimeRange}
            showArchived={showArchived} onShowArchivedChange={setShowArchived} />
          {q && <div className={styles.origins} role="group" aria-label="Include in search">
            <SessionFilterControls fields={originFields} value={filters} onChange={(key, checked) => preferenceSetters[key](checked)} />
          </div>}
        </div></>}
      {contentSearchStatus && <p className={styles.searchStatus} role="status">{contentSearchStatus}</p>}
      {sessionsError && !sessionsRefreshError ? <PageState error title="Could not load sessions" description={sessionsError}
        onRetry={loadSessions} retrying={sessionsFetching} /> : <SessionTable
        sessions={filteredSessions}
        showProject
        loading={sessionsLoading && sessions.length === 0}
        includeArchived={includeArchived}
        prefiltered={phone}
        activityPendingKeys={activityPendingKeys}
        snippets={snippets.size > 0 ? snippets : undefined}
        summaryOnlyIds={summaryOnlyIds.size > 0 ? summaryOnlyIds : undefined}
        emptyState={emptyState}
      />}
    </>
  );
}
