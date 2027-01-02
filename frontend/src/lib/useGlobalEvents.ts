import { PR_METADATA_KEY } from './prMetadataKey';
import { useEffect } from 'react';
import { notifyPromptDismissed } from './useToastNotify';
import { recheckNotifyData } from './useNotifyData';
import { markBackendReachable, probeBackend, startBackendMonitor } from './backendStatus';
import { onPageResume } from './pageResume';
import { watchKeepalive } from './sseKeepalive';
import type { QueuedMessage, Session } from './api';
import { clearSettingsCache } from './projectSettingsCache';
import { queryClient } from './queryClient';
import { queryEventRefresh } from './queryEventRefresh';
import { eventRefresh } from './eventRefresh';
import { retryFailingPolls } from './resilientPolling';
import { acceptSessionEvent, isCompactSessionSnapshot, resetSessionEventOrder } from './sessionEventOrder';
import { applyBackendStartProgress, refreshBackendDrafts } from './backendConversationDrafts';
import { remoteLog } from './remoteLog';
import { attachLiveNavBadges, resetLiveNavBadges } from './liveNavBadges';

/**
 * App-wide SSE subscriber for `/api/events`.
 *
 * Unlike the per-session SSE stream in `useSession` (which is only
 * connected for the session the user is currently viewing), this stream
 * carries cross-page broadcast events that every connected client
 * should react to regardless of which page they're on.
 *
 * Events handled:
 *   - `ocman.permission.resolved` / `ocman.question.resolved`: a prompt
 *     is no longer pending (auto-approved by the judge, or answered via
 *     the OpenCode TUI / another tab). Drops the matching prompt toast
 *     for that *background* session immediately instead of waiting for
 *     the next 10s `/api/sessions/notify` poll.
 *   - `ocman.permission.flagged`: the judge flagged a permission for
 *     human review. A new prompt now needs attention — force a notify
 *     recheck so the bell / favicon / toast surface it promptly.
 *   - `ocman.session.idle`: a session finished a turn. Force a recheck
 *     so the completed-but-unseen indicators update promptly.
 *   - `ocman.session.seen`: recheck and clear stale alerts in connected apps,
 *     including hidden windows where notification polling is paused.
 *
 * A single shared EventSource is reference-counted across all hook
 * consumers so we never open more than one connection per tab.
 */

let source: EventSource | null = null;
let stopWatch = () => {};
let refCount = 0;
let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
let reconnectAttempt = 0;
let justOpened = false;
let stopMonitor: (() => void) | null = null;
let unsubscribeResume: (() => void) | null = null;

const reconnectBaseMs = 1_000;
const reconnectMaxMs = 60_000;

function nextReconnectDelay(): number {
  const target = Math.min(reconnectMaxMs, reconnectBaseMs * 2 ** reconnectAttempt);
  reconnectAttempt += 1;
  return target / 2 + Math.random() * target / 2;
}

/** Payload shape carrying a session id (all broadcast events have one). */
type SessionEventPayload = {
  revision?: number;
  sessionID?: string;
  platform?: string;
  permissionId?: string;
  requestId?: string;
  reason?: string;
  messages?: QueuedMessage[];
  /**
   * Provisional session row carried by an ocman.session.changed
   * broadcast for a freshly-created session. Lets listeners insert the
   * row optimistically before the authoritative refetch lands. Absent
   * for change events that only know the id.
   */
  session?: Session;
  /** Fields that can be applied directly to an existing session row. */
  patch?: Partial<Session>;
};

function parsePayload(raw: string): SessionEventPayload | null {
  try {
    return JSON.parse(raw) as SessionEventPayload;
  } catch {
    return null;
  }
}

/**
 * Handle a prompt-resolved broadcast (permission or question): drop any
 * toast for the named session and force a notify recheck as a backstop
 * so the bell / favicon / OS-notification baselines also catch up.
 */
function handleResolved(raw: string): void {
  const parsed = parsePayload(raw);
  const sessionId = parsed?.sessionID;
  if (!sessionId) return;
  notifyPromptDismissed(sessionId);
  const requestId = parsed?.permissionId ?? parsed?.requestId;
  // Without its owner a prompt's identity is incomplete: only refresh.
  const platform = parsed?.platform;
  recheckNotifyData(requestId && platform ? {
    platform, sessionId, requestId,
    kind: parsed?.permissionId ? 'permission' : 'question',
  } : undefined);
}

/**
 * Handle a broadcast that should surface a session sooner (a permission
 * got flagged, or a session went idle): force a notify recheck so the
 * notification surfaces ahead of the next poll. No toast is dismissed.
 */
function handleSurface(raw: string): void {
  const parsed = parsePayload(raw);
  if (!parsed?.sessionID) return;
  recheckNotifyData();
}

// sessionChangedListeners: subscribers (e.g. the App-level query client)
// react to a session.changed broadcast by refreshing the session list,
// so a newly-created session appears immediately instead of on the next
// poll tick.
const sessionChangedListeners = new Set<(
  sessionId: string,
  session?: Session,
  patch?: Partial<Session>,
  platform?: string,
) => void>();

const projectsChangedListeners = new Set<() => void>();
export type GitCommandHint = {
  sessionID: string;
  action: 'push' | 'commit';
  remoteId: string;
  projectId: string;
  directory: string;
};
const gitCommandListeners = new Set<(hint: GitCommandHint) => void>();

export function onGitCommand(cb: (hint: GitCommandHint) => void): () => void {
  gitCommandListeners.add(cb);
  return () => gitCommandListeners.delete(cb);
}

function handleGitCommand(raw: string): void {
  try {
    const hint = JSON.parse(raw);
    if (!hint || typeof hint.sessionID !== 'string' || !hint.sessionID ||
        (hint.action !== 'push' && hint.action !== 'commit') ||
        typeof hint.remoteId !== 'string' || !hint.remoteId ||
        typeof hint.projectId !== 'string' || typeof hint.directory !== 'string') return;
    for (const cb of gitCommandListeners) cb(hint);
  } catch { /* Ignore malformed SSE payloads. */ }
}
const sessionActivityListeners = new Set<(sessionId: string, timeUpdated: number) => void>();

export function onSessionActivity(cb: (sessionId: string, timeUpdated: number) => void): () => void {
  sessionActivityListeners.add(cb);
  return () => sessionActivityListeners.delete(cb);
}

function handleSessionActivity(raw: string): void {
  try {
    const { sessionID, timeUpdated } = JSON.parse(raw);
    if (typeof sessionID !== 'string' || !sessionID ||
        typeof timeUpdated !== 'number' || !Number.isFinite(timeUpdated) || timeUpdated <= 0) return;
    for (const cb of sessionActivityListeners) cb(sessionID, timeUpdated);
  } catch { /* Ignore malformed SSE payloads. */ }
}
const inboxChangedListeners = new Set<() => void>();
const sessionModelsListeners = new Set<(change: ModelListChange) => void>();

/** A model list the backend read again: a session's, or that of a directory
 *  for a new conversation. */
export interface ModelListChange { platform: string; sessionID?: string; directory?: string }

/** Register a callback fired when a background refresh found a different
 *  model list than the one the backend answered with. */
export function onSessionModelsChanged(cb: (change: ModelListChange) => void): () => void {
  sessionModelsListeners.add(cb);
  return () => sessionModelsListeners.delete(cb);
}

function handleSessionModels(raw: string): void {
  try {
    const { platform, sessionID, directory } = JSON.parse(raw);
    if (typeof platform !== 'string' || (typeof sessionID !== 'string' && typeof directory !== 'string')) return;
    for (const cb of sessionModelsListeners) cb({ platform, sessionID, directory });
  } catch { /* Ignore malformed SSE payloads. */ }
}

export type StartStep = 'clone' | 'platform' | 'worktree' | 'session' | 'prompt';
export type StartStepState = 'active' | 'done' | 'error';
const startProgressListeners = new Set<(startId: string, step: StartStep, state: StartStepState) => void>();

/** Register a callback fired on every ocman.session.start.progress broadcast. */
export function onSessionStartProgress(cb: (startId: string, step: StartStep, state: StartStepState) => void): () => void {
  startProgressListeners.add(cb);
  return () => startProgressListeners.delete(cb);
}

function handleStartProgress(raw: string): void {
  try {
    const { startId, step, state } = JSON.parse(raw);
    if (typeof startId !== 'string' || typeof step !== 'string' || typeof state !== 'string') return;
    applyBackendStartProgress(startId, step, state);
    for (const cb of startProgressListeners) cb(startId, step as StartStep, state as StartStepState);
  } catch { /* Ignore malformed SSE payloads. */ }
}
const artifactCreatedListeners = new Set<() => void>();

/** Register a callback fired on every ocman.artifact.created broadcast. */
export function onArtifactCreated(cb: () => void): () => void {
  artifactCreatedListeners.add(cb);
  return () => artifactCreatedListeners.delete(cb);
}

export function onInboxChanged(cb: () => void): () => void {
  inboxChangedListeners.add(cb);
  return () => inboxChangedListeners.delete(cb);
}

export function onProjectsChanged(cb: () => void): () => void {
  projectsChangedListeners.add(cb);
  return () => projectsChangedListeners.delete(cb);
}

// A slow forge lookup finished after its request answered with stale data
// (PRLink.stale). The event carries nothing: the global stream is open to any
// signed-in client while the PR route is local-only, so every mounted PR view
// re-reads through the guarded route, which the backend now serves from cache.
// Popup queries wait for an initial read still in flight, which may be the
// stale one, and then read again; linked PR panes register below.
const prMetadataRefresh = queryEventRefresh(queryClient, [PR_METADATA_KEY]);
const prMetadataListeners = new Set<() => void>();
const prPaneRefresh = eventRefresh(async () => { for (const cb of prMetadataListeners) cb(); });

/** Register a callback fired after a stale sidebar PR read has been refreshed in the background. */
export function onPRMetadataUpdated(cb: () => void): () => void {
  prMetadataListeners.add(cb);
  return () => prMetadataListeners.delete(cb);
}

function handlePRMetadata(): void {
  prMetadataRefresh.schedule();
  prPaneRefresh.schedule();
}

function handleProjectsChanged(): void {
  void queryClient.invalidateQueries({ queryKey: ['project-identities'] });
  for (const cb of projectsChangedListeners) cb();
}

/**
 * Register a callback fired on every ocman.session.changed broadcast.
 * The second arg is a provisional session row when the event carries
 * one (freshly-created sessions), so listeners can insert it before the
 * authoritative refetch.
 * The fourth arg is the owning compound platform when supplied.
 */
export function onSessionChanged(
  cb: (sessionId: string, session?: Session, patch?: Partial<Session>, platform?: string) => void,
): () => void {
  sessionChangedListeners.add(cb);
  return () => sessionChangedListeners.delete(cb);
}

function handleSessionChanged(raw: string): void {
  const parsed = parsePayload(raw);
  const sessionId = parsed?.sessionID;
  if (!sessionId) return;
  if (!acceptSessionEvent(parsed)) {
    // A partial event overtook this row, or the read request sent when the row
    // could not be loaded. Applying the row could rewind that event, but dropping
    // either could lose a pending prompt, so ask for a read instead.
    if (parsed.platform && (!parsed.patch || isCompactSessionSnapshot(parsed.session, parsed.patch))) {
      for (const cb of sessionChangedListeners) cb(sessionId, undefined, undefined, parsed.platform);
    }
    return;
  }
  for (const cb of sessionChangedListeners) cb(sessionId, parsed?.session, parsed?.patch, parsed?.platform ?? parsed?.session?.platform);
}

const asidesChangedListeners = new Set<(sessionId: string) => void>();

/** Register a callback fired when a conversation's side questions change. */
export function onAsidesChanged(cb: (sessionId: string) => void): () => void {
  asidesChangedListeners.add(cb);
  return () => asidesChangedListeners.delete(cb);
}

function handleAsidesChanged(raw: string): void {
  const sessionId = parsePayload(raw)?.sessionID;
  if (sessionId) for (const cb of asidesChangedListeners) cb(sessionId);
}

// queueUpdatedListeners: the composer's queue view registers here so a
// follow-up-queue change broadcast (ocman.queue.updated) updates the list
// live — from any client, not just the one that mutated it (#58). The
// event carries the session's full queue, so listeners apply it directly
// without a refetch; messages is undefined only when the payload omitted
// it (older server / marshal miss), in which case listeners refetch.
const queueUpdatedListeners = new Set<(sessionId: string, messages?: QueuedMessage[]) => void>();

/** Register a callback fired on every ocman.queue.updated broadcast. */
export function onQueueUpdated(cb: (sessionId: string, messages?: QueuedMessage[]) => void): () => void {
  queueUpdatedListeners.add(cb);
  return () => queueUpdatedListeners.delete(cb);
}

/** Deliver a full queue from another stream (the conversation stream) to the same listeners. */
export function notifyQueueUpdated(sessionId: string, messages?: QueuedMessage[]): void {
  for (const cb of queueUpdatedListeners) cb(sessionId, messages);
}

function handleQueueUpdated(raw: string): void {
  const parsed = parsePayload(raw);
  const sessionId = parsed?.sessionID;
  if (!sessionId) return;
  notifyQueueUpdated(sessionId, parsed?.messages);
}

// connectListeners fire every time the shared /api/events stream (re)opens
// — the initial connect and every reconnect after a drop. Subscribers that
// mirror server state over this stream (e.g. the follow-up queue) reload
// from their endpoint on this signal to reconcile anything missed during
// the gap — the same "refetch on (re)connect, then live-update" pattern the
// conversation SSE uses.
const connectListeners = new Set<() => void>();

/** Register a callback fired whenever /api/events (re)connects. */
export function onSseConnect(cb: () => void): () => void {
  connectListeners.add(cb);
  return () => connectListeners.delete(cb);
}

const retryFailures = () => retryFailingPolls(queryClient);

function open(): void {
  if (source) return;
  const next = new EventSource('/api/events');
  source = next;
  attachLiveNavBadges(next);
  stopWatch = watchKeepalive(next, () => {
    void probeBackend();
    recycle();
  });
  next.addEventListener('ocman.settings.changed', () => {
    clearSettingsCache();
  });
  next.addEventListener('ocman.inbox.changed', () => {
    for (const cb of inboxChangedListeners) cb();
  });
  next.onopen = () => {
    resetSessionEventOrder();
    clearSettingsCache();
    reconnectAttempt = 0;
    // Ending an outage wakes the streams; this one just opened, so it stays.
    justOpened = true;
    markBackendReachable();
    justOpened = false;
    // Reconcile consumers after the first open and every replacement stream.
    for (const cb of connectListeners) cb();
    retryFailures();
  };
  next.addEventListener('ocman.permission.resolved', (e) => {
    handleResolved((e as MessageEvent).data);
  });
  next.addEventListener('ocman.question.resolved', (e) => {
    handleResolved((e as MessageEvent).data);
  });
  next.addEventListener('ocman.permission.flagged', (e) => {
    handleSurface((e as MessageEvent).data);
  });
  next.addEventListener('ocman.session.idle', (e) => {
    handleSurface((e as MessageEvent).data);
  });
  next.addEventListener('ocman.session.seen', (e) => {
    handleSurface((e as MessageEvent).data);
  });
  next.addEventListener('ocman.session.changed', (e) => {
    handleSessionChanged((e as MessageEvent).data);
  });
  next.addEventListener('ocman.session.activity', (e) => {
    handleSessionActivity((e as MessageEvent).data);
  });
  next.addEventListener('ocman.projects.changed', handleProjectsChanged);
  next.addEventListener('ocman.pr.metadata', handlePRMetadata);
  next.addEventListener('ocman.session.models', (e) => {
    handleSessionModels((e as MessageEvent).data);
  });
  next.addEventListener('ocman.git.command', (e) => {
    handleGitCommand((e as MessageEvent).data);
  });
  next.addEventListener('ocman.artifact.created', () => {
    for (const cb of artifactCreatedListeners) cb();
  });
  next.addEventListener('ocman.session.start.progress', (e) => {
    handleStartProgress((e as MessageEvent).data);
  });
  next.addEventListener('ocman.session.draft.updated', () => {
    void refreshBackendDrafts().catch((error) => remoteLog.error('Could not refresh conversation drafts', error));
  });
  next.addEventListener('ocman.queue.updated', (e) => {
    handleQueueUpdated((e as MessageEvent).data);
  });
  next.addEventListener('ocman.asides.changed', (e) => {
    handleAsidesChanged((e as MessageEvent).data);
  });
  next.onerror = () => {
    if (source !== next) return;
    stopWatch();
    next.close();
    source = null;
    resetLiveNavBadges();
    const delay = nextReconnectDelay();
    // Usually the first sign of an outage, also when no request is running.
    void probeBackend();
    reconnectTimer = setTimeout(() => {
      reconnectTimer = null;
      if (refCount > 0) open();
    }, delay);
  };
}

/**
 * Replace the stream after the user returns: it may be half-open with
 * missed events, or waiting out a long backoff. The new stream's onopen
 * runs the connect listeners, which reconcile the gap.
 */
function recycle(): void {
  if (justOpened) return;
  close();
  open();
}

function close(): void {
  if (reconnectTimer) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  stopWatch();
  source?.close();
  source = null;
  resetLiveNavBadges();
  reconnectAttempt = 0;
}

/**
 * Subscribe to the shared `/api/events` stream for the lifetime of the
 * mounted component. Mount once at the app root (alongside the other
 * notify hooks). Idempotent across multiple consumers.
 */
export function useGlobalEvents(): void {
  useEffect(() => {
    refCount += 1;
    if (refCount === 1) {
      stopMonitor = startBackendMonitor();
      open();
      unsubscribeResume = onPageResume(recycle);
      // React Query refetches on tab visibility only, not when a visible window regains focus.
      window.addEventListener('focus', retryFailures);
    }
    return () => {
      refCount = Math.max(0, refCount - 1);
      if (refCount === 0) stop();
    };
  }, []);
}

function stop(): void {
  stopMonitor?.();
  stopMonitor = null;
  unsubscribeResume?.();
  unsubscribeResume = null;
  window.removeEventListener('focus', retryFailures);
  close();
}

/** Test-only: tear down the shared connection and reset refcount. */
export function __resetForTests(): void {
  stop();
  resetSessionEventOrder();
  refCount = 0;
}

/** Test-only: dispatch a raw resolved payload through the handler. */
export function __handleResolvedForTests(raw: string): void {
  handleResolved(raw);
}

/** Test-only: dispatch a raw surface (flagged/idle) payload. */
export function __handleSurfaceForTests(raw: string): void {
  handleSurface(raw);
}

/** Test-only: dispatch a raw session.changed payload. */
export function __handleSessionChangedForTests(raw: string): void {
  handleSessionChanged(raw);
}

export function __handlePRMetadataForTests(): void {
  handlePRMetadata();
}

export function __handleProjectsChangedForTests(): void {
  handleProjectsChanged();
}

/** Test-only: dispatch a raw queue.updated payload. */
export function __handleQueueUpdatedForTests(raw: string): void {
  handleQueueUpdated(raw);
}

/** Test-only: dispatch a raw asides.changed payload. */
export function __handleAsidesChangedForTests(raw: string): void {
  handleAsidesChanged(raw);
}
