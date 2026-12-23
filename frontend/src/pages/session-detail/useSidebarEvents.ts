import { useEffect } from 'react';
import type { MutableRefObject } from 'react';
import { useApiStore } from '../../lib/apiStore';
import { isHistorySyncing } from '../../lib/api.requests';
import { compareSidebarActivity, filterInactiveChildren, mergeSidebarSessions } from '../../lib/sidebarHelpers';
import { filterVisibleSessions, hasBackgroundWork, hasPendingPrompt } from '../../lib/sessionVisibility';
import { onSessionActivity, onSessionChanged, onSseConnect } from '../../lib/useGlobalEvents';
import { remoteLog } from '../../lib/remoteLog';
import { eventRefresh } from '../../lib/eventRefresh';
import { getSidebarSessions, isSidebarStale, patchSessionLists, setSidebarSessions, setSidebarStale } from '../../lib/sessionsCache';
import { isCompactSessionSnapshot } from '../../lib/sessionEventOrder';
import { markCompactSidebarUpdate } from '../../lib/compactSidebarRows';

interface Options {
  enabled: boolean;
  enabledRef: MutableRefObject<boolean>;
  id?: string;
  loadRecentSessions: (signal?: AbortSignal) => Promise<void>;
  abortSignalRef: MutableRefObject<AbortController | null>;
  recentRequest: MutableRefObject<{ promise: Promise<void> } | null>;
  showArchivedRecentRef: MutableRefObject<boolean>;
  sidebarRecentHoursRef: MutableRefObject<number>;
  archiveRevisionRef: MutableRefObject<number>;
}

// SSE is the primary invalidation path. Reconnects reconcile missed events.
export function useSidebarEvents({ enabled, enabledRef, id, loadRecentSessions,
  abortSignalRef, recentRequest, showArchivedRecentRef, sidebarRecentHoursRef, archiveRevisionRef }: Options) {
  const peekSession = useApiStore((s) => s.peekSession);
  useEffect(() => {
    if (!enabled) return;
    const refresh = () => loadRecentSessions(abortSignalRef.current?.signal)
      .catch((err) => remoteLog.error('Failed to refresh recent sessions', err));
    let subscribed = true;
    const refreshAfterCurrent = async () => {
      await recentRequest.current?.promise.catch(() => {});
      if (subscribed) await refresh();
    };
    const changedRefresh = eventRefresh(refreshAfterCurrent);
    const requestRead = () => {
      setSidebarStale(true);
      changedRefresh.schedule();
    };
    // Catch up on events missed, or reads dropped, while not listening. Other
    // effects may start that read first, so check once they have run.
    if (isSidebarStale()) {
      void Promise.resolve(recentRequest.current?.promise).catch(() => {}).then(() => {
        if (subscribed && isSidebarStale()) return refresh();
      });
    }
    const handlePeekFailure = (message: string, err: unknown) => {
      if (!subscribed) return;
      // The sidebar only needs the durable row, not the in-flight conversation.
      if (isHistorySyncing(err)) requestRead();
      else remoteLog.error(message, err);
    };
    const unsubscribeChanged = onSessionChanged((sessionID, session, patch, platform) => {
      if (!enabledRef.current || document.hidden) return;
      if (isCompactSessionSnapshot(session, patch) && session.platform === platform) {
        const current = getSidebarSessions();
        const others = current.filter(row => row.id !== sessionID || row.platform !== platform);
        const eligible = filterInactiveChildren([session], id);
        const keep = eligible.length && (showArchivedRecentRef.current || !session.archived || session.status === 'busy' || hasBackgroundWork(session) || hasPendingPrompt(session) || session.pinned || session.snoozedUntil || session.id === id);
        // Track the event revision through the existing poll-race fence too.
        patchSessionLists(sessionID, patch!, platform);
        setSidebarSessions(mergeSidebarSessions(keep ? [session, ...others] : others, current, id, undefined, useApiStore.getState().pendingInterruptionReads));
        markCompactSidebarUpdate(session);
        return;
      }
      const matches = getSidebarSessions().filter(s => s.id === sessionID && (!platform || s.platform === platform));
      // Older unqualified events are safe only when the owner is unambiguous.
      if (patch && matches.length === 1) {
        const owner = matches[0].platform;
        patchSessionLists(sessionID, { ...patch,
          ...(patch.lastUserPromptAt !== undefined ? { lastUserPromptAt: Math.max(patch.lastUserPromptAt, matches[0].lastUserPromptAt ?? 0) } : {}),
          ...(patch.lastHaltAt !== undefined ? { lastHaltAt: Math.max(patch.lastHaltAt, matches[0].lastHaltAt ?? 0) } : {}),
          ...(patch.status === 'interrupted' && matches[0].status !== 'interrupted' ? { seen: false } : {}),
        }, owner);
        // Refresh the durable row before promoting it; never rank by arrival time.
        if ((!patch.status || patch.status === 'busy') && !patch.pendingPermission && !patch.pendingQuestion) return;
        const statusRow = getSidebarSessions().find(s => s.id === sessionID && s.platform === owner);
        const pendingReads = useApiStore.getState().pendingInterruptionReads;
        peekSession(sessionID, abortSignalRef.current?.signal, owner).then(({ session: row }) => {
          if (!subscribed || row.id !== sessionID || row.platform !== owner) return;
          const current = getSidebarSessions().find(s => s.id === sessionID && s.platform === owner);
          const readState = mergeSidebarSessions([row], current ? [current] : [], undefined, statusRow ? [statusRow] : [],
            { ...pendingReads, ...useApiStore.getState().pendingInterruptionReads })[0];
          const sameInterruption = row.status === 'interrupted' && current?.status === 'interrupted' && current.timeUpdated <= row.timeUpdated;
          patchSessionLists(sessionID, { ...(sameInterruption ? { seen: readState.seen, seenTimeUpdated: readState.seenTimeUpdated } : {}), lastTurnCompletedAt: Math.max(
            row.lastTurnCompletedAt ?? 0, current?.lastTurnCompletedAt ?? 0,
          ), lastUserPromptAt: readState.lastUserPromptAt, lastHaltAt: readState.lastHaltAt }, owner);
        }).catch((err) => handlePeekFailure('Failed to refresh completed session', err));
        return;
      }
      requestRead();
    });
    const unsubscribeConnect = onSseConnect(() => { void refreshAfterCurrent(); });
    const pendingActivity = new Map<string, number>();
    const hiddenSessions = new Set<string>();
    const unsubscribeActivity = onSessionActivity((sessionID, timeUpdated) => {
      if (!enabledRef.current || document.hidden) return;
      const session = getSidebarSessions().find((s) => s.id === sessionID);
      if (session) {
        // Per-token activity updates the label, never the ordering signal.
        if (compareSidebarActivity(session, { timeUpdated }) > 0) patchSessionLists(sessionID, { timeUpdated });
      } else if (!hiddenSessions.has(sessionID)) {
        const pending = pendingActivity.get(sessionID);
        pendingActivity.set(sessionID, Math.max(pending ?? 0, timeUpdated));
        if (pending !== undefined) return;
        const archiveRevision = archiveRevisionRef.current;
        peekSession(sessionID, abortSignalRef.current?.signal).then(({ session: row }) => {
          if (!subscribed) return;
          if (archiveRevision !== archiveRevisionRef.current) {
            requestRead();
            return;
          }
          const candidates = filterInactiveChildren([row], id);
          if (!candidates.length || (row.status !== 'busy' && !hasBackgroundWork(row) && !row.snoozedUntil && !row.pinned && !hasPendingPrompt(row) && row.id !== id && !showArchivedRecentRef.current && !filterVisibleSessions(candidates).length)) {
            hiddenSessions.add(sessionID);
            return;
          }
          // Replayed events get receipt times. Trust activity only on live rows.
          const live = row.status === 'busy';
          const since = Date.now() - sidebarRecentHoursRef.current * 60 * 60 * 1000;
          if (row.archived && !hasBackgroundWork(row) && !row.snoozedUntil && !row.pinned && !hasPendingPrompt(row) && row.id !== id && !live && row.timeUpdated < since) {
            hiddenSessions.add(sessionID);
            return;
          }
          const current = getSidebarSessions();
          const updated = live
            ? { ...row, timeUpdated: Math.max(row.timeUpdated, pendingActivity.get(sessionID) ?? 0) }
            : row;
          const next = mergeSidebarSessions([updated, ...current.filter((s) => s.id !== sessionID)], current, id);
          setSidebarSessions(next);
        }).catch((err) => handlePeekFailure('Failed to refresh active session', err))
          .finally(() => { pendingActivity.delete(sessionID); });
      }
    });
    return () => {
      unsubscribeChanged();
      unsubscribeConnect();
      unsubscribeActivity();
      subscribed = false;
      changedRefresh.dispose();
    };
  }, [loadRecentSessions, abortSignalRef, peekSession, id, enabled,
    enabledRef, recentRequest, showArchivedRecentRef, sidebarRecentHoursRef, archiveRevisionRef]);
}
