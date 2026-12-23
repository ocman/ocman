import { useSyncExternalStore } from 'react';
import { hashKey, type QueryKey } from '@tanstack/react-query';
import type { Session } from './api';
import { queryClient } from './queryClient';
import { useApiStore } from './apiStore';
import { compareSidebarCompletion, computeSidebarHash } from './sidebarHelpers';
import { insertProvisionalSession } from './queries';

/**
 * The session list lives in one place: the react-query `['sessions', …]`
 * key family. Server lists (Dashboard, project pages, the palette, …) use
 * `useSessions` params as the second segment; the sidebar's merged list,
 * which keeps SSE-derived optimistic fields across polls, is the
 * `SIDEBAR_SESSIONS_KEY` entry. Optimistic patches go through
 * `patchSessionLists`, so every view sees them.
 */
export const SESSIONS_KEY = ['sessions'] as const;
export const SIDEBAR_SESSIONS_KEY = ['sessions', { view: 'sidebar' }] as const;

const EMPTY: Session[] = [];

// The sidebar list is client-merged state, not a fetch: it never refetches
// on its own and survives navigation away from the sidebar.
queryClient.setQueryDefaults(SIDEBAR_SESSIONS_KEY, { staleTime: Infinity, gcTime: Infinity });

export function isSidebarSessionsKey(key: QueryKey): boolean {
  return (key[1] as { view?: string } | undefined)?.view === 'sidebar';
}

// True while the sidebar list needs a read that starts after the latest event it
// could not apply. It outlives the sidebar's listeners, so closing the drawer
// cannot drop the request. Query invalidation cannot carry this: any patch to
// the cached list resets it.
let sidebarStale = false;
export function setSidebarStale(stale: boolean): void { sidebarStale = stale; }
export function isSidebarStale(): boolean { return sidebarStale; }
/** Record a session event that no live sidebar is there to apply. */
export function noteSidebarEvent(): void {
  if (!queryClient.getQueryCache().find({ queryKey: SIDEBAR_SESSIONS_KEY })?.isActive()) sidebarStale = true;
}

export function getSidebarSessions(): Session[] {
  return queryClient.getQueryData<Session[]>(SIDEBAR_SESSIONS_KEY) ?? EMPTY;
}

const sidebarHash = hashKey(SIDEBAR_SESSIONS_KEY);
function subscribeSidebar(onChange: () => void) {
  // Query cache events fire synchronously, unlike observer notifications
  // (batched to a later tick), so a flushSync'd write renders at once.
  return queryClient.getQueryCache().subscribe((event) => {
    if (event.query.queryHash === sidebarHash) onChange();
  });
}

/** The sidebar's merged session list. */
export function useSidebarSessionList(): Session[] {
  return useSyncExternalStore(subscribeSidebar, getSidebarSessions);
}

/**
 * Replace the sidebar list (from the poll, archive, or tests). Rows whose
 * interruption was read while the request ran stay read; identical lists
 * are skipped so memoised project groups don't rebuild.
 */
export function setSidebarSessions(sessions: Session[]): void {
  const store = useApiStore.getState();
  const reads = store.pendingInterruptionReads;
  const rows = sessions.map(s => {
    const read = reads[`${s.platform}:${s.id}`];
    if (!read || s.status !== 'interrupted' || s.timeUpdated > read.timeUpdated || (s.seen && s.seenTimeUpdated >= read.timeUpdated)) return s;
    return { ...s, seen: true, seenTimeUpdated: Math.max(s.seenTimeUpdated, read.timeUpdated) };
  });
  const current = queryClient.getQueryData<Session[]>(SIDEBAR_SESSIONS_KEY);
  if (current && computeSidebarHash(current) === computeSidebarHash(rows)) return;
  // A completed cold-load read stays pending until its sidebar row exists.
  const pendingInterruptionReads = Object.fromEntries(Object.entries(reads)
    .filter(([key, read]) => !read.confirmed || !sessions.some(s => `${s.platform}:${s.id}` === key)));
  useApiStore.setState({ pendingInterruptionReads });
  queryClient.setQueryData(SIDEBAR_SESSIONS_KEY, rows);
}

/**
 * Optimistically merge `patch` into every cached copy of a session. The
 * sidebar list is re-sorted, and a status change bumps the row's status
 * revision so an in-flight poll doesn't overwrite it.
 *
 * `platform` (the compound owner, e.g. `r-<id>:opencode`) identifies the
 * session: two owners can hold the same id. Without it the patch applies
 * only when one owner holds that id, never to every same-id row.
 */
export function patchSessionLists(id: string, patch: Partial<Session>, platform?: string): void {
  const owners = platform === undefined ? ownersOf(id) : [platform];
  if (owners.length !== 1) return;
  const owner = owners[0];
  const matches = (s: Session) => s.id === id && s.platform === owner;
  const patchEntries = Object.entries(patch) as [keyof Session, Session[keyof Session]][];
  if (patchEntries.length === 0) return;
  const changesRow = (s: Session) => patchEntries.some(([k, v]) => !Object.is(s[k], v));
  const sidebarRow = getSidebarSessions().find(matches);
  let sidebarUpdated = false;
  for (const [key, rows] of queryClient.getQueriesData<Session[]>({ queryKey: SESSIONS_KEY })) {
    if (!Array.isArray(rows) || !rows.some((s) => matches(s) && changesRow(s))) continue;
    const next = rows.map(s => matches(s) ? { ...s, ...patch } : s);
    if (isSidebarSessionsKey(key)) {
      next.sort(compareSidebarCompletion);
      sidebarUpdated = true;
    }
    queryClient.setQueryData(key, next);
  }
  if (sidebarRow && sidebarUpdated && (patch.status !== undefined || 'notice' in patch)) {
    const rev = `${sidebarRow.platform}:${id}`;
    useApiStore.setState(state => ({ recentStatusRevisions: { ...state.recentStatusRevisions, [rev]: (state.recentStatusRevisions[rev] ?? 0) + 1 } }));
  }
}

/**
 * Show a brand-new session everywhere at once: every loaded server list
 * (see insertProvisionalSession) and the top of the sidebar. The next
 * poll reconciles the stub with the real row.
 */
/** The platforms holding `id` across the cached lists. */
function ownersOf(id: string): (string | undefined)[] {
  const owners = new Set<string | undefined>();
  for (const [, rows] of queryClient.getQueriesData<Session[]>({ queryKey: SESSIONS_KEY })) {
    if (Array.isArray(rows)) for (const s of rows) if (s.id === id) owners.add(s.platform);
  }
  return [...owners];
}

export function seedSessionLists(session: Session): void {
  insertProvisionalSession(queryClient, session);
  queryClient.setQueryData<Session[]>(SIDEBAR_SESSIONS_KEY, (rows = EMPTY) => [session, ...rows.filter((s) => s.id !== session.id)]);
}
