import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import type { Dispatch, MutableRefObject, SetStateAction } from 'react';
import { api, type Session } from '../../lib/api';
import { useApiStore } from '../../lib/apiStore';
import { useUiStore } from '../../lib/uiStore';
import { hasBackgroundWork, hasPendingPrompt } from '../../lib/sessionVisibility';
import { filterInactiveChildren, mergeSidebarSessions, pickNextSessionAfterArchive, resolveOpenSession, sidebarNavigableSessions } from '../../lib/sidebarHelpers';
import { remoteLog } from '../../lib/remoteLog';
import { useActivityScope } from '../../lib/activityScopes';
import { useSessionFilterPreference } from '../../lib/useSessionFilterPreference';
import { SESSION_FILTER_DEFAULTS } from '../../lib/sessionListFilters';
import { flushSync } from 'react-dom';
import { useQuery } from '@tanstack/react-query';
import { beginCompactSidebarRead, finishCompactSidebarRead, preserveCompactSidebarRows } from '../../lib/compactSidebarRows';
import { queryClient } from '../../lib/queryClient';
import { useDocumentVisible } from '../../lib/usePanelVisible';
import { withDeadline } from '../../lib/coalescedRefresh';
import { useSidebarEvents } from './useSidebarEvents';
import { snapshotPollingDelay } from '../../lib/snapshotJSON';
import { SIDEBAR_SESSIONS_KEY, getSidebarSessions, isSidebarStale, patchSessionLists, setSidebarSessions, setSidebarStale, useSidebarSessionList } from '../../lib/sessionsCache';

/**
 * Reconciliation backstop for events missed while disconnected. Normal
 * updates arrive through the global SSE stream.
 */
const SIDEBAR_REFRESH_MS = 3 * 60 * 1000;

/**
 * Newest rows per refresh. Sticky asks the backend to add older rows that must
 * stay visible: pinned, snoozed, busy, background work and pending prompts.
 * An unbounded read visits every retained session on each refresh.
 */
const SIDEBAR_PAGE = { limit: 500, sticky: 1 } as const;

/**
 * Progress of the first list read. `failed` and `retrying` last until a read
 * succeeds; once `ready`, later failures keep the rows that are already shown.
 */
export type RecentSessionsLoad = 'loading' | 'failed' | 'retrying' | 'ready';

export interface UseSidebarSessionsOptions {
  enabled?: boolean;
  /** The active session id from the URL. */
  id: string | undefined;
  /** Resolved session id once the page has loaded the detail. */
  sessionId: string | undefined;
  /** Abort signal that fires on session change / unmount. */
  abortSignalRef: MutableRefObject<AbortController | null>;
  /** Navigate handler, used after archiving the current session.
   *  The page passes react-router-dom's `useNavigate()` directly. */
  navigate: (to: string) => void;
}

export interface UseSidebarSessionsResult {
  recentSessions: Session[];
  /** Stable ref-mirror so palette commands can read it without re-registering. */
  recentSessionsRef: MutableRefObject<Session[]>;
  recentSessionsLoad: RecentSessionsLoad;
  retryRecentSessions: () => void;
  archivingSessionIds: Set<string>;
  archiveError: string | null;
  showArchivedRecent: boolean;
  setShowArchivedRecent: Dispatch<SetStateAction<boolean>>;
  /** force is for explicit conversation navigation, never background polling. */
  loadRecentSessions: (signal?: AbortSignal, force?: boolean) => Promise<void>;
  handleArchiveSession: (e: React.MouseEvent, target: Session) => void;
  handlePinSession: (e: React.MouseEvent, target: Session) => void;
}

/**
 * Owns everything the Recent Sessions sidebar needs:
 *
 *   - the list of sessions in the last 72 h, refreshed from global SSE
 *     invalidations with a slow reconciliation poll. It lives in the
 *     react-query session cache (lib/sessionsCache) so SSE-derived optimistic writes
 *     from the session-detail page survive navigation; the poll then
 *     merges over them (see mergeSidebarSessions for which fields are
 *     sticky and which the server owns);
 *   - the archived-session toggle and its ref-mirror;
 *   - the optimistic archive flow, hiding rows immediately until the
 *     server confirms the archive or an error restores them;
 *   - the optimistic pin toggle with revert-on-failure.
 *
 * Cross-cutting writes (status mirror, permission/question mirror,
 * seen mirror) go directly to the cache via patchSessionLists so
 * they win over any concurrent poll replace.
 */
export function useSidebarSessions({
  enabled = true,
  id,
  sessionId,
  abortSignalRef,
  navigate,
}: UseSidebarSessionsOptions): UseSidebarSessionsResult {
  const enabledRef = useRef(enabled);
  useLayoutEffect(() => { enabledRef.current = enabled; }, [enabled]);
  useActivityScope(enabled ? 'sessions' : undefined);
  const { sessions: getSessions, session: getSession, archiveSession, pinSession } = api;
  const cachedSessions = useSidebarSessionList();
  const sidebarRecentHours = useUiStore((s) => s.sidebarRecentHours);

  // Mirror the configured window into a ref so refresh callbacks read
  // the latest value without re-creating loadRecentSessions.
  const sidebarRecentHoursRef = useRef(sidebarRecentHours);
  useEffect(() => {
    sidebarRecentHoursRef.current = sidebarRecentHours;
  }, [sidebarRecentHours]);

  const [recentSessionsLoad, setRecentSessionsLoad] = useState<RecentSessionsLoad>(() => getSidebarSessions().length === 0 ? 'loading' : 'ready');
  const [archivingSessionIds, setArchivingSessionIds] = useState<Set<string>>(new Set());
  const recentSessions = useMemo(() => cachedSessions.filter(session => !archivingSessionIds.has(session.id)), [cachedSessions, archivingSessionIds]);
  const [archiveError, setArchiveError] = useState<string | null>(null);
  const [showArchivedRecent, setShowArchivedRecent] = useSessionFilterPreference('archived', SESSION_FILTER_DEFAULTS.showArchived);

  // Reads started before a successful archive must not republish its old row.
  const archiveRevisionRef = useRef(0);
  const showArchivedRecentRef = useRef(showArchivedRecent);

  const recentSessionsRef = useRef<Session[]>([]);
  useEffect(() => {
    recentSessionsRef.current = recentSessions;
  }, [recentSessions]);

  // Fallback for the open session when it falls outside the recent
  // window / the backend's fetch limit: fetched once by id and cached
  // here so reconciliation doesn't repeatedly hit /api/session. Reset when the
  // active session changes.
  const openSessionFallbackRef = useRef<Session | null>(null);
  useEffect(() => {
    openSessionFallbackRef.current = null;
  }, [id]);

  const recentRequest = useRef<{ key: string; signal?: AbortSignal; force: boolean; promise: Promise<void> } | null>(null);
  const loadRecentSessions = useCallback(function load(signal?: AbortSignal, force = false): Promise<void> {
    if (!force && (!enabledRef.current || document.hidden)) return Promise.resolve();
    const key = JSON.stringify([id, sidebarRecentHoursRef.current]);
    if (recentRequest.current?.key === key && !recentRequest.current.signal?.aborted) {
      if (force && !recentRequest.current.force) return recentRequest.current.promise.catch(() => {}).then(() => load(signal, true));
      return recentRequest.current.promise;
    }
    setRecentSessionsLoad((state) => state === 'failed' ? 'retrying' : state);
    const promise = withDeadline(15_000, async (signal) => {
      const archiveRevision = archiveRevisionRef.current;
      const requestStart = getSidebarSessions();
      const compactRead = beginCompactSidebarRead(signal);
      const wasStale = isSidebarStale();
      let applied = false;
      setSidebarStale(false);
      const startedStatusRevisions = useApiStore.getState().recentStatusRevisions;
      const pendingReads = useApiStore.getState().pendingInterruptionReads;
      try {
        // /api/sessions can serialize a Go nil slice as JSON `null`;
        // coerce here so .find() / filterVisibleSessions never see null.
        const result = (await getSessions({ sinceHours: sidebarRecentHoursRef.current, ...SIDEBAR_PAGE, view: 'sidebar' }, signal)) ?? [];
        if (signal?.aborted || !force && (!enabledRef.current || document.hidden)) return;
        // Hide settled native agents, but retain independent subsessions.
        const rooted = filterInactiveChildren(result, id);
        // When the open session is outside the recent window or page, fetch it once
        // by id so it is always present in the sidebar.
        const fallback = openSessionFallbackRef.current;
        const liveFallback = fallback && getSidebarSessions().find(s => s.id === fallback.id && s.platform === fallback.platform);
        if (fallback && liveFallback) {
          openSessionFallbackRef.current = { ...fallback, seen: liveFallback.seen, seenTimeUpdated: liveFallback.seenTimeUpdated };
        }
        const resolved = await resolveOpenSession({
          id,
          fetched: result,
          cached: openSessionFallbackRef.current,
          fetchById: async (sid) => (await getSession(sid, 1, 0, signal)).session,
          onError: (err) => {
            if (force) throw err;
            remoteLog.warn('sidebar open-session fallback fetch failed', { sessionID: id, error: err });
          },
        });
        if (signal?.aborted || !force && (!enabledRef.current || document.hidden)) return;
        if (archiveRevision !== archiveRevisionRef.current) {
          const request = recentRequest.current;
          void request?.promise.then(() => load(request.signal, force))
            .catch((err) => remoteLog.error('Failed to refresh sessions after archive', err));
          return;
        }
        openSessionFallbackRef.current = resolved.cache;
        const visible = showArchivedRecentRef.current ? rooted : rooted.filter((s) => s.status === 'busy' || hasBackgroundWork(s) || s.snoozedUntil || s.pinned || !s.archived || hasPendingPrompt(s));
        const current = resolved.session;
        const candidates = current && !visible.some((s) => s.id === current.id)
          ? [current, ...visible]
          : visible;
        const merged = mergeSidebarSessions(
          candidates,
          getSidebarSessions(),
          id,
          requestStart,
          { ...pendingReads, ...useApiStore.getState().pendingInterruptionReads },
          { started: startedStatusRevisions, current: useApiStore.getState().recentStatusRevisions },
        );

        const reconciled = preserveCompactSidebarRows(merged, getSidebarSessions(), compactRead);
        if (force) flushSync(() => setSidebarSessions(reconciled));
        else setSidebarSessions(reconciled);
        applied = true;
        setRecentSessionsLoad('ready');
      } catch (e) {
        if (e instanceof DOMException && e.name === 'AbortError') return;
        throw e;
      } finally {
        finishCompactSidebarRead(compactRead);
        if (wasStale && !applied) setSidebarStale(true);
      }
    }, signal);
    const request = { key, signal, force, promise };
    recentRequest.current = request;
    // Every read ends here, whatever started it. A read that was replaced leaves
    // the outcome to its successor, and an aborted or dropped one is no failure.
    const settle = (failed: boolean) => {
      if (recentRequest.current !== request) return;
      recentRequest.current = null;
      setRecentSessionsLoad((state) => state === 'retrying' || (failed && state === 'loading') ? 'failed' : state);
    };
    void promise.then(() => settle(false), () => settle(!signal?.aborted));
    return promise;
  }, [getSessions, getSession, id]);

  // Not forced: a forced read also fails when only the open session is missing.
  // The button is on screen, so the closed-sidebar and hidden-page checks pass.
  const retryRecentSessions = useCallback(() => {
    void loadRecentSessions(abortSignalRef.current?.signal)
      .catch((err) => remoteLog.error('Failed to refresh recent sessions', err));
  }, [loadRecentSessions, abortSignalRef]);

  const reconcileRecentSessions = useCallback(async (signal?: AbortSignal) => {
    const pending = recentRequest.current;
    const key = JSON.stringify([id, sidebarRecentHoursRef.current]);
    if (pending?.key === key && !pending.signal?.aborted) await pending.promise.catch(() => {});
    if (!signal?.aborted) await loadRecentSessions(signal);
  }, [id, loadRecentSessions]);

  // Initial load when the sidebar is empty or the active session isn't present
  // yet. Global SSE keeps an already-loaded sidebar live without refetching all
  // 500 rows on every session click.
  useEffect(() => {
    if (!sessionId || !enabled) return;
    const current = getSidebarSessions();
    if (current.length > 0 && current.some((row) => row.id === id)) {
      setRecentSessionsLoad((state) => state === 'loading' ? 'ready' : state);
      return;
    }
    void reconcileRecentSessions(abortSignalRef.current?.signal)
      .catch((err) => remoteLog.error('Failed to refresh recent sessions', err));
    // abortSignalRef is intentionally read at call-time, not as a dep.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionId, id, reconcileRecentSessions, enabled]);

  // Re-fetch when the user toggles the archived view (skip the very
  // first render — the sessionId effect above already loaded once).
  const showArchivedRecentMounted = useRef(true);
  useEffect(() => {
    showArchivedRecentRef.current = showArchivedRecent;
    if (showArchivedRecentMounted.current) {
      showArchivedRecentMounted.current = false;
      return;
    }
    void loadRecentSessions(abortSignalRef.current?.signal)
      .catch((err) => remoteLog.error('Failed to refresh recent sessions', err));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [showArchivedRecent, loadRecentSessions]);

  useSidebarEvents({ enabled, enabledRef, id, loadRecentSessions, abortSignalRef,
    recentRequest, showArchivedRecentRef, sidebarRecentHoursRef, archiveRevisionRef });

  const visible = useDocumentVisible();
  useQuery({
    queryKey: SIDEBAR_SESSIONS_KEY,
    queryFn: async () => {
      await loadRecentSessions(abortSignalRef.current?.signal);
      return getSidebarSessions();
    },
    initialData: getSidebarSessions,
    enabled: enabled && visible,
    staleTime: 0,
    refetchOnMount: false, // The session-change effect owns the first load.
    refetchOnWindowFocus: 'always',
    refetchInterval: () => snapshotPollingDelay('/api/sessions', { sinceHours: sidebarRecentHoursRef.current, ...SIDEBAR_PAGE, view: 'sidebar' }, SIDEBAR_REFRESH_MS),
    retry: false,
  }, queryClient);

  const archivingSessionIdsRef = useRef(archivingSessionIds);
  archivingSessionIdsRef.current = archivingSessionIds;
  const handleArchiveSession = useCallback((e: React.MouseEvent, target: Session) => {
    e.stopPropagation();
    if (archivingSessionIdsRef.current.has(target.id)) return;
    // Capture the adjacent visible session before the archived row disappears.
    const isCurrent = target.id === id;
    const nextSession = isCurrent
      ? pickNextSessionAfterArchive(sidebarNavigableSessions(recentSessionsRef.current), target.id)
      : undefined;
    setArchiveError(null);
    setArchivingSessionIds((prev) => new Set(prev).add(target.id));
    archiveSession(target.platform, target.id, target.timeUpdated, true)
      .then(() => {
        archiveRevisionRef.current += 1;
        // Remember the just-closed session so it can be reopened via the
        // Alt+Shift+N "reopen last closed session" shortcut.
        useApiStore.getState().pushClosedSession({
          platform: target.platform,
          id: target.id,
          timeUpdated: target.timeUpdated,
        });
        setSidebarSessions(getSidebarSessions().flatMap((session) => session.id !== target.id ? [session]
          : showArchivedRecentRef.current || session.status === 'busy' || hasBackgroundWork(session) || session.pinned || hasPendingPrompt(session) ? [{ ...session, archived: true }] : []));
        if (isCurrent) {
          // No session left: stay on the detail page with the `new`
          // sentinel so the sidebar + empty-detail hint show instead
          // of bouncing to the dashboard.
          navigate(nextSession ? `/session/${nextSession.id}` : '/session/new');
        }
      })
      .catch((err) => {
        remoteLog.error('Failed to archive session', err);
        setArchiveError('Could not archive session. Please try again.');
      })
      .finally(() => {
        setArchivingSessionIds((prev) => {
          const next = new Set(prev);
          next.delete(target.id);
          return next;
        });
      });
  }, [archiveSession, id, navigate]);

  const handlePinSession = useCallback((e: React.MouseEvent, target: Session) => {
    e.stopPropagation();
    const nextPinned = !target.pinned;
    // Optimistic update — flip the pin in place immediately so the
    // sort settles without waiting for the server.
    patchSessionLists(target.id, { pinned: nextPinned, pinnedAt: nextPinned ? Date.now() : 0 }, target.platform);
    pinSession(target.platform, target.id, nextPinned).catch((err) => {
      remoteLog.error('Failed to pin/unpin session', err);
      // Revert on failure.
      patchSessionLists(target.id, { pinned: target.pinned, pinnedAt: target.pinnedAt }, target.platform);
    });
  }, [pinSession]);

  return {
    recentSessions,
    recentSessionsRef,
    recentSessionsLoad,
    retryRecentSessions,
    archivingSessionIds,
    archiveError,
    showArchivedRecent,
    setShowArchivedRecent,
    loadRecentSessions,
    handleArchiveSession,
    handlePinSession,
  };
}
