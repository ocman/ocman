import { useCallback, useEffect, useRef, useState, type Dispatch, type MutableRefObject } from 'react';
import { useApiStore } from '../../lib/apiStore';
import { APIError, AuthError, isHistorySyncing } from '../../lib/api.requests';
import { HISTORY_SYNC_DELAYS_MS, HISTORY_SYNC_STALLED } from '../../lib/historySyncRetry';
import type { SessionDetail } from '../../lib/api.types';
import { initialSessionView, seedDeltaOwnedFields, type SessionView } from '../../lib/sessionReducer';
import { onPageResume } from '../../lib/pageResume';
import { watchKeepalive } from '../../lib/sseKeepalive';
import { conversationStreamUrl, createConversationStream, type StreamDebugEvent } from '../../lib/conversation/conversationStream';
import { reduceConversation } from '../../lib/conversation/conversationReducer';
import { eventsAfter, parseCursor, type AgentNotice, type OceEnvelope } from '../../lib/conversation/events';
import type { LiveSessionAction } from '../../lib/conversation/liveSessionView';
import { notifyQueueUpdated } from '../../lib/useGlobalEvents';
import { isSessionPageRestore, latestPage, storedMessageIds, viewFromDetail } from './sessionView';
import type { UseSessionOptions, UseSessionStatus } from './useSession';

/**
 * Records the messages a read returned as stored history and returns the
 * stream cursor it covers, if any.
 */
function readCoverage(detail: SessionDetail, stored: Set<string>): string | undefined {
  for (const id of storedMessageIds(detail)) stored.add(id);
  return detail.stream?.cursor || undefined;
}

/** Coalesces history commits that land together into one read. */
export const COMMIT_READ_DELAY_MS = 250;

interface Options {
  sessionId?: string;
  routedPlatform?: string;
  fetchSession: NonNullable<UseSessionOptions['fetchSession']>;
  reconnectDelay: (attempt: number) => number;
  pageSize: number;
  debug: boolean;
  dispatch: Dispatch<LiveSessionAction>;
  viewRef: MutableRefObject<SessionView>;
  loadMoreAbortRef: MutableRefObject<AbortController | null>;
  loadMoreInFlightRef: MutableRefObject<boolean>;
  storedIdsRef: MutableRefObject<Set<string>>;
  syncStoredIds: () => void;
  setLoadingMore: (loading: boolean) => void;
  setTotalMessages: Dispatch<import('react').SetStateAction<number>>;
}

/** Owns the initial load, reconciliation, and the session event connection. */
export function useSessionLifecycle({ sessionId, routedPlatform, fetchSession, reconnectDelay, pageSize, debug,
  dispatch, viewRef, loadMoreAbortRef, loadMoreInFlightRef, storedIdsRef, syncStoredIds, setLoadingMore, setTotalMessages }: Options) {
  const candidate = sessionId ? useApiStore.getState().getCachedSession(sessionId) : null;
  const cached = candidate && (!routedPlatform || candidate.session.platform === routedPlatform) ? candidate : null;
  const [status, setStatus] = useState<UseSessionStatus>(cached ? 'live' : 'loading');
  const [loading, setLoading] = useState(!cached);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [refreshing, setRefreshing] = useState(!!cached);
  const [historyReady, setHistoryReady] = useState(false);
  const [historyGeneration, setHistoryGeneration] = useState(0);
  const historyGenerationRef = useRef(0);
  const [refreshError, setRefreshError] = useState<string | null>(null);
  const [sseReconnecting, setSseReconnecting] = useState(false);
  const [sseNextRetryAt, setSseNextRetryAt] = useState<number | null>(null);
  const [sseDebugEvents, setSseDebugEvents] = useState<StreamDebugEvent[]>([]);
  const [changesDirtyTick, setChangesDirtyTick] = useState(0);
  const [notice, setNotice] = useState<{ sessionId: string; platform?: string; notice: AgentNotice } | null>(null);
  const [movedTo, setMovedTo] = useState<{ from: string; id: string; platform: string } | null>(null);
  if (movedTo && (movedTo.from !== sessionId || (movedTo.id === sessionId && movedTo.platform === routedPlatform))) {
    setMovedTo(null);
  }
  const dismissAgentNotice = useCallback(() => setNotice(null), []);
  const abortRef = useRef<AbortController | null>(null);
  const reloadRef = useRef<() => Promise<void>>(async () => {});
  const refreshRef = useRef<() => Promise<void>>(async () => {});
  const retryNowRef = useRef<() => void>(() => {});
  const entryRef = useRef({ id: sessionId, platform: routedPlatform, opened: isSessionPageRestore(sessionId) });
  const setCachedSession = useApiStore((s) => s.setCachedSession);
  const updateCachedSession = useApiStore((s) => s.updateCachedSession);
  const reload = useCallback(async () => reloadRef.current(), []);
  const refresh = useCallback(async () => refreshRef.current(), []);
  const retryNow = useCallback(() => retryNowRef.current(), []);

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- notices belong to this stream, not the next session
    setNotice(null);
    if (entryRef.current.id !== sessionId || entryRef.current.platform !== routedPlatform) entryRef.current = { id: sessionId, platform: routedPlatform, opened: false };
    storedIdsRef.current = new Set();
    syncStoredIds();
    if (!sessionId) { setStatus('loading'); return; }
    setHistoryReady(false);
    if (sessionId === 'new') {
      dispatch({ type: 'load', view: initialSessionView(sessionId) });
      setStatus('live');
      setLoading(false);
      setLoadError(null);
      setRefreshing(false);
      setRefreshError(null);
      setTotalMessages(0);
      return;
    }
    // Reset immediately to the target, preserving delta ownership in cached text.
    const nextCandidate = useApiStore.getState().getCachedSession(sessionId);
    const nextCached = nextCandidate && (!routedPlatform || nextCandidate.session.platform === routedPlatform) ? nextCandidate : null;
    if (nextCached) {
      storedIdsRef.current = new Set(nextCached.storedIds ?? storedMessageIds(nextCached));
      syncStoredIds();
    }
    const nextInitial: SessionView = nextCached
      ? { ...viewFromDetail(sessionId, nextCached), _statusFresh: false, _deltaOwnedFields: seedDeltaOwnedFields(nextCached.parts) }
      : initialSessionView(sessionId);
    dispatch({ type: 'load', view: nextInitial });
    setStatus(nextCached ? 'live' : 'loading');
    setLoading(!nextCached);
    setLoadError(null);
    setRefreshing(!!nextCached);
    setRefreshError(null);
    setTotalMessages(nextCached?.totalMessages || nextCached?.session.messageCount || 0);

    let cancelled = false;
    // Page restores and subsequent reads cannot undo another client's archive.
    let opened = entryRef.current.opened;
    let evtSource: EventSource | null = null;
    let stopWatch = () => {};
    let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
    let fetchRetryTimer: ReturnType<typeof setTimeout> | undefined;
    let fetchRetryAttempt = 0;
    let syncRetryAttempt = 0;
    let attempt = 0;
    let recoveryEvents: OceEnvelope[] | null = null;
    // Events received while the latest read is in flight.
    let readEvents: OceEnvelope[] | null = null;
    let commitTimer: ReturnType<typeof setTimeout> | undefined;
    let recoveryMode: 'recover' | 'restore' = 'recover';
    let upstreamFailed = false;
    let readBlocked = false;
    const hasContent = () => viewRef.current.sessionId === sessionId && viewRef.current.session !== null;
    // Reconcile by default: SSE leads the database, so replacement can lose text.
    const doFetch = async (requestedMode: 'replace' | 'reconcile' | 'recover' | 'restore' = 'reconcile') => {
      clearTimeout(fetchRetryTimer);
      fetchRetryTimer = undefined;
      events.flush();
      // A routine refresh must not cancel an authoritative recovery and
      // replace it with union merging (e.g. a child arriving during recovery).
      const mode = recoveryEvents && requestedMode === 'reconcile' ? recoveryMode : requestedMode;
      // A reconcile that supersedes recovery must keep its original replay
      // fence. The newer REST read can still lag the final streamed response,
      // and idle/turn-end events have already cleared the live-turn ledger.
      const sinceFence: OceEnvelope[] = recoveryEvents && requestedMode === 'reconcile' ? [...recoveryEvents] : [];
      recoveryEvents = mode === 'recover' || mode === 'restore' ? sinceFence : null;
      if (mode === 'recover' || mode === 'restore') recoveryMode = mode;
      abortRef.current?.abort();
      const controller = new AbortController();
      abortRef.current = controller;
      const fence: OceEnvelope[] = [];
      readEvents = fence;
      // Live status seen after this point outranks the response's.
      const statusRevision = viewRef.current._statusRevision ?? 0;
      try {
        const detail = await fetchSession(sessionId, pageSize, 0, controller.signal, routedPlatform, opened);
        if (cancelled || controller.signal.aborted) return false;
        // A link to a platform session that joined a conversation serves that conversation.
        if (detail.session.id.startsWith('ocm_') && (detail.session.id !== sessionId ||
          (routedPlatform && detail.session.platform && routedPlatform !== detail.session.platform))) {
          setMovedTo({ from: sessionId, id: detail.session.id, platform: detail.session.platform });
          return false;
        }
        opened = true;
        entryRef.current.opened = true;
        events.flush();
        if (cancelled || controller.signal.aborted) return false;
        // The owner composes streamed content history lacks up to the cursor;
        // only later events are newer than the read.
        const cursor = readCoverage(detail, storedIdsRef.current);
        syncStoredIds();
        setHistoryReady(true);
        // Fence reading seeks before a replacement can discard their window.
        if (mode !== 'reconcile') {
          setHistoryGeneration(++historyGenerationRef.current);
        }
        if (mode === 'recover' || mode === 'restore') {
          loadMoreAbortRef.current?.abort();
          loadMoreInFlightRef.current = false;
          setLoadingMore(false);
          dispatch({ type: 'recover', view: viewFromDetail(sessionId, detail), sinceFence: eventsAfter(sinceFence, cursor),
            restoreLiveFields: mode === 'restore', covered: parseCursor(cursor ?? '') !== null });
        } else dispatch({ type: 'load', view: viewFromDetail(sessionId, detail), mode, statusRevision, sinceFence: eventsAfter(fence, cursor) });
        setTotalMessages(detail.totalMessages || detail.session.messageCount || 0);
        setLoadError(null);
        setRefreshing(false);
        setRefreshError(detail.historyRetryOffset == null ? null : 'Earlier messages could not be loaded. Retry to fetch them.');
        setCachedSession(sessionId, {
          session: { ...detail.session, contextTokenCount: detail.session.contextTokenCount ?? detail.contextTokenCount },
          sessionTree: detail.sessionTree,
          messages: detail.messages,
          parts: detail.parts,
          storedIds: detail.messages.filter((m) => storedIdsRef.current.has(m.id)).map((m) => m.id),
          totalMessages: detail.totalMessages || detail.session.messageCount || 0,
          compactions: detail.compactions,
          contextTokenCount: detail.contextTokenCount,
          reportedUsage: detail.reportedUsage,
          defaultAgent: detail.defaultAgent,
          defaultModel: detail.defaultModel,
          warnings: detail.warnings,
        });
        setStatus((prev) => prev === 'loading' || prev === 'error' ? 'live' : prev);
        setLoading(false);
        fetchRetryAttempt = 0;
        syncRetryAttempt = 0;
        readBlocked = false;
        if (recoveryEvents === sinceFence) recoveryEvents = null;
        return true;
      } catch (err) {
        if (cancelled || controller.signal.aborted) return false;
        if (err instanceof DOMException && err.name === 'AbortError') return false;
        const syncing = isHistorySyncing(err);
        const syncDelay = syncing ? HISTORY_SYNC_DELAYS_MS[syncRetryAttempt] : undefined;
        const waitForSync = syncDelay !== undefined;
        const message = syncing ? HISTORY_SYNC_STALLED : err instanceof Error ? err.message : 'Failed to load session';
        // A live HTTP stream can stay healthy after a REST repair fails. Do
        // not depend on another lifecycle edge to heal the missing content.
        readBlocked = err instanceof AuthError || (err instanceof APIError && err.status < 500 && err.status !== 408 && err.status !== 429);
        if (!readBlocked && (!syncing || waitForSync)) {
          const delay = syncDelay ?? Math.min(1_000 * 2 ** Math.min(fetchRetryAttempt++, 4), 15_000);
          fetchRetryTimer = setTimeout(() => {
            if (waitForSync) syncRetryAttempt++;
            void doFetch(mode === 'replace' ? 'replace' : 'reconcile');
          }, delay);
        }
        if (waitForSync) {
          setRefreshError(null);
          setLoadError(null);
          if (!hasContent()) {
            setLoading(true);
            setStatus('loading');
          }
          return false;
        }
        setRefreshing(false);
        setLoading(false);
        if (hasContent()) { setRefreshError(message); return false; }
        setLoadError(message);
        setStatus('error');
        return false;
      } finally {
        if (readEvents === fence) readEvents = null;
      }
    };
    const events = createConversationStream({
      notice: (notice) => { if (!cancelled) setNotice({ sessionId, platform: routedPlatform, notice }); },
      sessionId, dispatch: (action) => {
        recoveryEvents?.push(...action.envelopes);
        readEvents?.push(...action.envelopes);
        dispatch(action);
      },
      reconcile: () => doFetch('reconcile'),
      recover: () => doFetch('recover'),
      upstream: (error) => {
        if (cancelled) return;
        upstreamFailed = !!error;
        setStatus(error ? 'reconnecting' : 'live');
        setSseReconnecting(!!error);
        setRefreshError(error);
      },
      dirty: () => setChangesDirtyTick((t) => t + 1),
      // History stored what it trailed. A settled conversation rereads it to
      // fill anything the stream missed; a running turn reconciles at its end.
      // Merging keeps older pages the user loaded; removals arrive as events.
      committed: () => {
        clearTimeout(commitTimer);
        commitTimer = setTimeout(() => {
          if (viewRef.current.sessionId === sessionId && viewRef.current.session?.status === 'busy') return;
          void doFetch('reconcile');
        }, COMMIT_READ_DELAY_MS);
      },
      queue: (messages) => notifyQueueUpdated(sessionId, messages),
      hasStale: () => viewRef.current.sessionId === sessionId && !!viewRef.current._stale?.size,
      isBusy: () => !readBlocked && viewRef.current.sessionId === sessionId && viewRef.current.session?.status === 'busy',
      debug: debug ? (rows) => setSseDebugEvents((prev) => [...prev, ...rows].slice(-50)) : undefined,
    });
    reloadRef.current = async () => { fetchRetryAttempt = syncRetryAttempt = 0; if (hasContent()) setRefreshing(true); await doFetch('replace'); };
    refreshRef.current = async () => { fetchRetryAttempt = syncRetryAttempt = 0; if (hasContent()) setRefreshing(true); await doFetch('reconcile'); };
    const connect = () => {
      if (cancelled) return;
      stopWatch();
      // Resume from the last folded envelope; the server decides whether it can.
      evtSource = new EventSource(conversationStreamUrl(sessionId, routedPlatform, events.cursor()));
      stopWatch = watchKeepalive(evtSource, () => {
        // Even a stream that never opened may have missed events.
        retryNowRef.current();
      });
      evtSource.onopen = () => {
        if (cancelled) return;
        attempt = 0;
        setStatus(upstreamFailed ? 'reconnecting' : 'live');
        setSseReconnecting(upstreamFailed);
        setSseNextRetryAt(null);
      };
      // Reconciling waits for the hello: a resumed stream needs no refetch.
      events.attach(evtSource);
      evtSource.onerror = () => {
        if (cancelled) return;
        events.flush();
        stopWatch();
        evtSource?.close();
        evtSource = null;
        const delay = reconnectDelay(attempt);
        attempt += 1;
        setStatus('reconnecting');
        setSseReconnecting(true);
        setSseNextRetryAt(Date.now() + delay);
        reconnectTimer = setTimeout(connect, delay);
      };
    };
    retryNowRef.current = () => {
      if (cancelled) return;
      if (reconnectTimer) { clearTimeout(reconnectTimer); reconnectTimer = null; }
      evtSource?.close();
      evtSource = null;
      setSseNextRetryAt(null);
      connect();
    };
    // A cached page may have missed removals while unmounted. Rebuild it
    // authoritatively, preserving only stream events observed during the read.
    void doFetch('restore');
    connect();
    const unsubscribeResume = onPageResume(() => retryNowRef.current());
    return () => {
      cancelled = true;
      clearTimeout(fetchRetryTimer);
      clearTimeout(commitTimer);
      unsubscribeResume();
      const pending = events.dispose();
      // Cache pending events without dispatching them into the next session.
      // This is a state snapshot ref, not a DOM node: cleanup needs its latest view.
      if (pending.length && viewRef.current.sessionId === sessionId) {
        // eslint-disable-next-line react-hooks/exhaustive-deps
        const outgoing = reduceConversation(viewRef.current, pending);
        const page = latestPage(outgoing.messages, outgoing.parts, pageSize);
        const storedIds = page.messages.filter((m) => storedIdsRef.current.has(m.id)).map((m) => m.id);
        updateCachedSession(sessionId, (prev) => ({ ...prev, ...page, storedIds }));
      }
      abortRef.current?.abort();
      abortRef.current = null;
      loadMoreAbortRef.current?.abort();
      loadMoreAbortRef.current = null;
      // Injected fetchers may ignore abort. Abandon their pagination slot now.
      loadMoreInFlightRef.current = false;
      setLoadingMore(false);
      stopWatch();
      evtSource?.close();
      evtSource = null;
      if (reconnectTimer) { clearTimeout(reconnectTimer); reconnectTimer = null; }
      retryNowRef.current = () => {};
      setSseReconnecting(false);
      setSseNextRetryAt(null);
      setSseDebugEvents([]);
    };
    // Options are captured for the session. Owner changes restart the stream.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionId, routedPlatform]);

  return { status, loading, loadError, refreshing, refreshError, historyReady, historyGeneration, historyGenerationRef,
    sseReconnecting, sseNextRetryAt, sseDebugEvents, changesDirtyTick, reload, refresh, retryNow,
    agentNotice: notice?.sessionId === sessionId && notice?.platform === routedPlatform ? notice?.notice : undefined,
    dismissAgentNotice, movedTo: movedTo && movedTo.from === sessionId && (movedTo.id !== sessionId || movedTo.platform !== routedPlatform) ? movedTo : null };
}
