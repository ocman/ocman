import { useCallback, useEffect, useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useApiStore } from '../../lib/apiStore';
import { useUiStore } from '../../lib/uiStore';
import { cleanTitle, shortPath } from '../../lib/format';
import { usePageTitle, useSetHeaderInfo } from '../../lib/headerContext';
import { recheckNotifyData } from '../../lib/useNotifyData';
import { onSessionChanged, onSseConnect } from '../../lib/useGlobalEvents';
import { remoteLog } from '../../lib/remoteLog';
import { projectRootForDirectory } from '../../lib/worktrees';
import type { SessionMetadata } from '../../lib/sessionReducer';
import { pickNextSessionAfterArchive, sidebarNavigableSessions } from '../../lib/sidebarHelpers';
import { getSidebarSessions, patchSessionLists } from '../../lib/sessionsCache';

export interface UseSessionSeenOptions {
  session: SessionMetadata | null;
  patchSession: (patch: Partial<SessionMetadata>) => void;
  detailReady?: boolean;
}

/**
 * Per-session-open bookkeeping: mark the session seen (server + both
 * local copies), record it as recently opened, and publish the header
 * info + document title.
 */
export function useSessionSeen({ session, patchSession, detailReady = true }: UseSessionSeenOptions): void {
  const navigate = useNavigate();
  const [visible, setVisible] = useState(() => !document.hidden);
  useEffect(() => {
    const onVisibility = () => setVisible(!document.hidden);
    document.addEventListener('visibilitychange', onVisibility);
    return () => document.removeEventListener('visibilitychange', onVisibility);
  }, []);
  const recordOpenedSession = useUiStore((state) => state.recordOpenedSession);
  const markSessionSeen = useApiStore((state) => state.markSessionSeen);
  const setInfo = useSetHeaderInfo();
  usePageTitle(cleanTitle(session?.title) || 'Session');

  // Read acknowledgements never change archive or snooze state.
  const sessionSeenId = session?.id;
  const sessionSeenPlatform = session?.platform;
  const sessionSeenUpdated = session?.timeUpdated || 0;
  const sessionSeenInterrupted = session?.status === 'interrupted';
  const lastMarked = useRef(0);
  const knownArchive = useRef({ archived: false, snoozedUntil: 0 });
  const liveArchiveOnEntry = useRef(false);
  useEffect(() => {
    liveArchiveOnEntry.current = false;
  }, [sessionSeenId, sessionSeenPlatform]);
  useEffect(() => {
    if (liveArchiveOnEntry.current) {
      // The first detail response can predate an archive update already seen.
      if (detailReady) liveArchiveOnEntry.current = false;
      return;
    }
    // An archived sidebar row can fill in a stale detail on entry. An active
    // sidebar row cannot rule out an archive the cached detail already knows.
    const row = detailReady ? undefined : getSidebarSessions().find(row => row.id === sessionSeenId && row.platform === sessionSeenPlatform && row.archived);
    knownArchive.current = {
      archived: row?.archived ?? !!session?.archived,
      snoozedUntil: (row ? row.snoozedUntil : session?.snoozedUntil) ?? 0,
    };
  }, [sessionSeenId, sessionSeenPlatform, session?.archived, session?.snoozedUntil, detailReady]);
  const detailReadyRef = useRef(detailReady);
  useEffect(() => { detailReadyRef.current = detailReady; }, [detailReady]);
  const pendingMark = useRef<(() => void) | null>(null);
  const closeArchivedSession = useCallback((snoozedUntil?: number) => {
    if (!sessionSeenId || !sessionSeenPlatform) return;
    const store = useApiStore.getState();
    const candidates = sidebarNavigableSessions(getSidebarSessions()).filter((row) => !row.archived || row.id === sessionSeenId);
    const next = pickNextSessionAfterArchive(candidates, sessionSeenId);
    const patch = { archived: true, ...(snoozedUntil ? { snoozedUntil } : {}) };
    patchSession(patch);
    patchSessionLists(sessionSeenId, patch, sessionSeenPlatform);
    store.updateCachedSession(sessionSeenId, (cached) => ({ ...cached, session: { ...cached.session, ...patch } }));
    navigate(next ? `/session/${next.id}` : '/session/new', { replace: true });
  }, [sessionSeenId, sessionSeenPlatform, patchSession, navigate]);
  const markSeen = useCallback((platform: string, id: string, updated: number) => {
    if (document.hidden) return;
    lastMarked.current = updated;
    patchSessionLists(id, { seen: true, seenTimeUpdated: updated }, platform);
    const request = sessionSeenInterrupted
      ? markSessionSeen(platform, id, updated, true)
      : markSessionSeen(platform, id, updated);
    void request
      .then(() => {
        recheckNotifyData();
      })
      .catch((err) => remoteLog.error('Failed to mark session seen', err));
  }, [markSessionSeen, sessionSeenInterrupted]);

  useEffect(() => {
    if (!visible || !sessionSeenId || !sessionSeenPlatform) return;
    recordOpenedSession(sessionSeenId);
    patchSession({ seen: true });
    markSeen(sessionSeenPlatform, sessionSeenId, sessionSeenUpdated);
    return () => {
      // A quick departure still acknowledges the latest content actually shown.
      pendingMark.current?.();
      pendingMark.current = null;
    };
  // Entry bookkeeping runs once per identity, not on every streamed update.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sessionSeenId, sessionSeenPlatform, sessionSeenInterrupted, visible]);

  // The entry can come from cache. Coalesce newer authoritative/streamed
  // timestamps so its stale watermark does not leave the open session unread.
  useEffect(() => {
    if (!visible || !sessionSeenId || !sessionSeenPlatform || sessionSeenUpdated <= lastMarked.current) return;
    const mark = () => {
      markSeen(sessionSeenPlatform, sessionSeenId, sessionSeenUpdated);
      pendingMark.current = null;
    };
    pendingMark.current = mark;
    const timer = setTimeout(() => {
      if (document.hidden) return;
      mark();
      patchSession({ seen: true });
    }, 500);
    return () => clearTimeout(timer);
  }, [sessionSeenId, sessionSeenPlatform, sessionSeenUpdated, markSeen, patchSession, visible]);

  // Upstream renames (OpenCode auto-title, TUI /rename, another tab). For a
  // slow client the hub merges patches, and collapses anything involving an
  // identity-only change into one identity-only event, so re-read the title
  // on those. Owner-scoped lifecycle patches also update the open header.
  const peekSession = useApiStore((state) => state.peekSession);
  useEffect(() => {
    if (!sessionSeenId) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    // Bumped by every title event and every fetch; a response applies only
    // if nothing newer happened while it was in flight.
    let revision = 0;
    const controller = new AbortController();
    const refreshMetadata = () => {
      if (timer !== undefined) return;
      timer = setTimeout(() => {
        timer = undefined;
        const requested = ++revision;
        peekSession(sessionSeenId, controller.signal, sessionSeenPlatform)
          .then(({ session: row }) => {
            if (requested !== revision) return;
            if (row.archived && !row.snoozedUntil && !knownArchive.current.archived) closeArchivedSession();
            else if (row.title) patchSession({ title: row.title });
            knownArchive.current = { archived: !!row.archived, snoozedUntil: row.snoozedUntil ?? 0 };
          })
          .catch((err) => { if (!controller.signal.aborted) remoteLog.error('Failed to refresh session metadata', err); });
      }, 250);
    };
    const unsubscribe = onSessionChanged((changedId, _session, patch, platform) => {
      if (changedId !== sessionSeenId) return;
      if (platform && platform !== sessionSeenPlatform) return;
      if (platform && patch?.status) patchSession({ status: patch.status, resetsAt: patch.resetsAt ?? 0 });
      if (patch?.archived !== undefined) {
        revision++;
        const previous = knownArchive.current;
        const snoozedUntil = patch.archived ? patch.snoozedUntil ?? previous.snoozedUntil : 0;
        knownArchive.current = { archived: patch.archived, snoozedUntil };
        if (!detailReadyRef.current) liveArchiveOnEntry.current = true;
        if (patch.archived && (!previous.archived || (snoozedUntil > 0 && snoozedUntil !== previous.snoozedUntil))) {
          closeArchivedSession(snoozedUntil);
        } else patchSession({ archived: patch.archived, ...(patch.snoozedUntil !== undefined ? { snoozedUntil: patch.snoozedUntil } : {}) });
        return;
      }
      if (patch?.title) {
        revision++;
        patchSession({ title: patch.title });
        return;
      }
      if (!patch) refreshMetadata();
    });
    const unsubscribeConnect = onSseConnect(refreshMetadata);
    return () => {
      unsubscribe();
      unsubscribeConnect();
      revision++;
      clearTimeout(timer);
      controller.abort();
    };
  }, [sessionSeenId, sessionSeenPlatform, patchSession, peekSession, closeArchivedSession]);

  // Header info.
  useEffect(() => {
    if (!session) return;
    const s = session;
    setInfo({
      sessionId: s.id,
      sessionTitle: cleanTitle(s.title) || 'Untitled',
      sessionPlatform: s.platform,
      sessionProject: shortPath(projectRootForDirectory(s.directory)),
      sessionProjectFull: s.directory,
      sessionRemoteId: s.remoteId,
      sessionRemoteName: s.remoteName,
      sessionRemoteStale: s.stale,
    });
    return () => setInfo({});
  }, [session, setInfo]);
}
