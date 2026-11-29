import type { GitInfo, Session } from '../../lib/api';
import { nestSessions } from '../../lib/nestSessions';
import { checkoutKey } from '../../lib/projectIdentity';
import { sessionAttentionKey } from '../../lib/sessionAttention';
import { matchesSessionListFilters, type SessionListFilters } from '../../lib/sessionListFilters';
import { matchesSessionSearch } from './sidebarSessionSearch';

export function sidebarMainSections({ recent, query, gitInfos, filters, hidden, drawerKeys, activeId, activePlatform }: {
  recent: Session[];
  query: string;
  gitInfos: Record<string, GitInfo>;
  filters: SessionListFilters;
  hidden: ReadonlySet<string>;
  drawerKeys: ReadonlySet<string>;
  activeId?: string;
  activePlatform?: string;
}) {
  const matches = (session: Session) =>
    !session.pinned && !drawerKeys.has(sessionAttentionKey(session)) &&
    matchesSessionListFilters(session, filters, hidden,
      !query || matchesSessionSearch(query, session, gitInfos[checkoutKey(session.directory, session.remoteId)] ?? gitInfos[session.directory]),
      activePlatform && session.platform !== activePlatform ? undefined : activeId);
  const pins = recent.filter((session) => session.pinned && !session.snoozedUntil && !drawerKeys.has(sessionAttentionKey(session)))
    .sort((a, b) => b.pinnedAt - a.pinnedAt);
  const flat = recent.filter(matches);

  // Move visible descendants with their pinned ancestor, even across projects.
  const candidates = pins.length ? [...pins, ...flat] : [];
  const pinnedKeys = new Set<string>();
  let pinnedDepth: number | undefined;
  for (const { session, depth } of nestSessions(candidates)) {
    if (pinnedDepth !== undefined && depth <= pinnedDepth) pinnedDepth = undefined;
    if (session.pinned) pinnedDepth ??= depth;
    if (pinnedDepth !== undefined) pinnedKeys.add(sessionAttentionKey(session));
  }
  const isInPinned = (session: Session) => pinnedKeys.has(sessionAttentionKey(session));
  return {
    pinned: candidates.filter(isInPinned),
    flat: flat.filter((session) => !isInPinned(session)),
  };
}
