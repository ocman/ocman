import './SessionTable.css';
import './PhoneTables.css';
import type { ReactNode } from 'react';
import type { Session } from '../lib/api';
import { filterVisibleSessions } from '../lib/sessionVisibility';
import { nestSessions } from '../lib/nestSessions';
import { SkeletonTable } from './Skeleton';
import { DataTable } from './DataTable';
import { SessionTableRow } from './SessionTableRow';
import { useSessionTableArchive } from './useSessionTableArchive';
import { InlineAlert } from './InlineAlert';
import { SortableHeader } from './SortableHeader';
import { ACTIVITY_DEFINITIONS, sessionCost } from '../lib/listActivity';
import { sortBy, useUrlSort } from '../lib/useUrlSort';

const SORT_KEYS = ['prompts', 'duration', 'cost', 'started'] as const;
type SortKey = typeof SORT_KEYS[number];
const sortValue = (s: Session, key: SortKey) => ({ prompts: s.messageCount, duration: s.durationMs, cost: sessionCost(s), started: s.timeCreated })[key];
export { ShortPath, GitStatusLine } from './SessionTableDetails';

interface Props {
  sessions: Session[];
  showProject: boolean;
  loading?: boolean;
  includeArchived?: boolean;
  /** Custom empty state, shown after applying row visibility rules. */
  emptyState?: ReactNode;
  /** The caller already applied the shared archive/snooze/pending-prompt rules. */
  prefiltered?: boolean;
  /** Owner-qualified `${platform}:${id}` keys whose accounting is not ready. */
  activityPendingKeys?: ReadonlySet<string>;
  /** Matched conversation text excerpts keyed by session ID. */
  snippets?: ReadonlyMap<string, string>;
  /** Session IDs returned only from content search without full activity metadata. */
  summaryOnlyIds?: ReadonlySet<string>;
}

export function SessionTable({ sessions, showProject, loading, includeArchived, prefiltered, activityPendingKeys, snippets, summaryOnlyIds, emptyState }: Props) {
  const { archivingSessionIds, locallyArchivedSessionIds, archiveError, handleArchiveSession } = useSessionTableArchive();
  const sort = useUrlSort(SORT_KEYS);

  if (loading) {
    return <SkeletonTable columns={[...(showProject ? ['Session', 'Project'] : ['Session']), 'Prompts', 'Duration', 'Cost', 'Started', '']} label="Loading sessions" />;
  }

  const colCount = showProject ? 7 : 6;
  const visibleSessions = (includeArchived || prefiltered ? sessions : filterVisibleSessions(sessions))
    .filter(session => !archivingSessionIds.has(session.id))
    .filter(session => includeArchived || !locallyArchivedSessionIds.has(session.id));

  if (!visibleSessions.length) {
    if (emptyState) return <>{archiveError && <InlineAlert>{archiveError}</InlineAlert>}{emptyState}</>;
    return (
      <DataTable className="phone-session-table">
        <tbody>
          <tr>
            <td colSpan={colCount} style={{ textAlign: 'center', color: 'var(--text-dim)', padding: 24 }}>
              {includeArchived ? 'No sessions found' : 'No active sessions found'}
            </td>
          </tr>
        </tbody>
      </DataTable>
    );
  }

  const sortedSessions = (() => {
    if (!sort.key) return visibleSessions;
    const key = sort.key;
    const unknown = (s: Session) => !!summaryOnlyIds?.has(s.id) && (key !== 'started' || s.timeCreated <= 0);
    const known = sortBy(visibleSessions.filter((s) => !unknown(s)), sort, sortValue);
    const trailing = visibleSessions.filter(unknown);
    return trailing.length > 0 ? [...known, ...trailing] : known;
  })();

  return (
    <>
    {archiveError && <InlineAlert>{archiveError}</InlineAlert>}
    <DataTable className="phone-session-table">
      <thead>
        <tr>
          <th>Session</th>
          {showProject && <th>Project</th>}
          <SortableHeader column="prompts" sort={sort} numeric description={ACTIVITY_DEFINITIONS.prompts}>Prompts</SortableHeader>
          <SortableHeader column="duration" sort={sort} numeric description={ACTIVITY_DEFINITIONS.duration}>Duration</SortableHeader>
          <SortableHeader column="cost" sort={sort} numeric description={ACTIVITY_DEFINITIONS.cost}>Cost</SortableHeader>
          <SortableHeader column="started" sort={sort}>Started</SortableHeader>
          <th style={{ width: 44 }} />
        </tr>
      </thead>
      <tbody>
        {nestSessions(sortedSessions).map(({ session, depth }) => <SessionTableRow
          key={session.id} session={session} depth={depth} showProject={showProject}
          activityPending={activityPendingKeys?.has(`${session.platform}:${session.id}`)}
          snippet={snippets?.get(session.id)}
          summaryOnly={summaryOnlyIds?.has(session.id)}
          archiving={archivingSessionIds.has(session.id)} onArchive={(event, row) => { void handleArchiveSession(event, row); }} />)}
      </tbody>
    </DataTable>
    </>
  );
}
