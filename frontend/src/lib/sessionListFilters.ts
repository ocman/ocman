import type { Session } from './api';
import { hasPendingPrompt } from './sessionVisibility';

export const SESSION_FILTER_DEFAULTS = {
  alwaysShowPrompts: true,
  showArchived: false,
  showSnoozed: false,
  showChildren: true,
  showFactory: false,
  showRoutines: false,
  showPlugins: false,
};
export type SessionListFilters = typeof SESSION_FILTER_DEFAULTS;
export type SessionOriginFilters = Pick<SessionListFilters, 'showFactory' | 'showRoutines' | 'showPlugins'>;

export const SESSION_FILTER_FIELDS = [
  ['alwaysShowPrompts', 'Always show prompts'],
  ['showArchived', 'Show archived'],
  ['showSnoozed', 'Show snoozed'],
  ['showChildren', 'Show children'],
  ['showFactory', 'Show factory'],
  ['showRoutines', 'Show routines'],
  ['showPlugins', 'Show plugins'],
] as const;

type LineageRow = Pick<Session, 'platform' | 'id' | 'parentId' | 'creator'>;

/**
 * Whether a creator link nests or hides its session. A plugin session's launches
 * are provenance only: the plugin session stays hidden, and what it started is a top-level row.
 */
export const hasCreatorLink = (session: Pick<Session, 'creator'>) => !!session.creator && session.creator.origin !== 'plugin';

// Remote platforms are `r-<remote>:<platform>`; local ones carry no owner.
const owner = (platform = '') => platform.slice(0, Math.max(0, platform.indexOf(':')));

/**
 * Resolves parent and creator links to row keys. Ocman IDs are unique per owner,
 * so a conversation that switched platforms keeps children from earlier
 * platforms; native IDs stay scoped to their connection.
 */
export function lineageParents(sessions: Iterable<Pick<Session, 'platform' | 'id'>>) {
  const canonical = new Map<string, string>();
  for (const s of sessions) if (s.id.startsWith('ocm_')) canonical.set(`${owner(s.platform)}\0${s.id}`, `${s.platform}\0${s.id}`);
  const resolve = (id: string, platform: string) => canonical.get(`${owner(platform)}\0${id}`) ?? `${platform}\0${id}`;
  return (session: LineageRow) => {
    if (session.parentId) return resolve(session.parentId, session.platform);
    if (session.creator && hasCreatorLink(session)) return resolve(session.creator.sessionId, session.creator.platform);
  };
}

/**
 * Parents whose origin and archive state a row inherits in the session list.
 * A session that a plugin session started for the user is the user's own, so
 * its creator link only shows lineage.
 */
export function inheritedParents(sessions: readonly Session[]) {
  const rows = new Map(sessions.map((s) => [`${s.platform}\0${s.id}`, s]));
  const parentKey = lineageParents(sessions);
  const isPlugin = (key?: string) => {
    for (const seen = new Set<string>(); key && !seen.has(key);) {
      seen.add(key);
      const row = rows.get(key);
      if (row?.origin === 'plugin') return true;
      key = row?.parentId && parentKey(row); // a plugin session's subagent
    }
    return false;
  };
  return (session: Session) => {
    const parent = parentKey(session);
    return session.parentId || !isPlugin(parent) ? parent : undefined;
  };
}

export function hiddenSessionOrigins(sessions: readonly Session[], { showFactory, showRoutines, showPlugins }: SessionOriginFilters): Set<string> {
  const hidden = new Set<string>();
  const children = new Map<string, string[]>();
  const parentKey = inheritedParents(sessions);
  for (const session of sessions) {
    const key = `${session.platform}\0${session.id}`;
    if ((!showFactory && session.factoryAttemptId) || (!showRoutines && session.routineId)
      || (!showPlugins && session.origin === 'plugin')) hidden.add(key);
    const parent = parentKey(session);
    if (!parent) continue;
    const siblings = children.get(parent) ?? [];
    siblings.push(key);
    children.set(parent, siblings);
  }
  // Set iteration includes newly-added descendants; membership also stops cycles.
  for (const key of hidden) {
    for (const child of children.get(key) ?? []) hidden.add(child);
  }
  return hidden;
}

/** Shared sidebar/phone rules. Snoozing wins even over pins and pending prompts. */
export function matchesSessionListFilters(session: Session, filters: SessionListFilters, hidden: ReadonlySet<string>, matchesSearch = true, activeId?: string): boolean {
  if (session.snoozedUntil && !filters.showSnoozed) return false;
  if (session.id === activeId || session.pinned || filters.alwaysShowPrompts && hasPendingPrompt(session)) return true;
  return !hidden.has(`${session.platform}\0${session.id}`)
    && (session.snoozedUntil ? filters.showSnoozed : filters.showArchived || !session.archived)
    && (filters.showChildren || !session.parentId && !hasCreatorLink(session))
    && matchesSearch;
}
