// SessionDetail page — the orchestrator.
//
// Rewritten on top of `useSession` (single reducer, one SSE stream)
// and `usePendingSend` (optimistic user bubble outside the view).
// See docs/adr/0010-fold-live-session-state-through-pure-reducers.md.
//
// The page is large because it owns orchestration: sidebar, header,
// palette commands, shortcuts, tmux, capabilities, prompt handling,
// etc. The SSE/state pipeline itself is now small and centralised in
// `useSession`; the page is mostly props plumbing from there to the
// individual UI surfaces.

import { ChildStatusContext } from '../../lib/workflowAgents';
import { useState, useEffect, useLayoutEffect, useRef, useMemo, useCallback } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { flushSync } from 'react-dom';
import { useStickyNavigate } from '../../lib/useStickyNavigate';
import { useSyncRef } from '../../lib/useSyncRef';
import { sidebarNavigableSessions } from '../../lib/sidebarHelpers';
import * as Toast from '@radix-ui/react-toast';
import './SessionDetail.css';
import { api } from '../../lib/api';
import { cleanTitle } from '../../lib/format';
import type { MessageBookmark } from '../../lib/messageBookmarks';
import { useMessageBookmarks } from './useMessageBookmarks';
import { storedMessageIds } from './sessionView';
import { OcmanRuntimeProvider } from '../../components/OcmanRuntimeProvider';
import { AssistantThread } from '../../components/AssistantThread';
import { ConversationViewContext, useSessionConversationView } from '../../lib/conversationView';
import type { ComposerHandle } from '../../components/assistant/Composer';
import { lazyComponent } from '../../components/lazyComponent';
import { SessionTerminalDock } from '../../components/SessionTerminalDock';
import { ErrorBoundary } from '../../components/ErrorBoundary';
import { RateLimitBanner } from '../../components/RateLimitBanner';
import './ComposerNotices.css';
import { SessionBackgroundTasksNotice } from './SessionBackgroundTasksNotice';
import { PermissionModeLock } from '../../components/PermissionModeLock';
import { SessionAutoApproveToggle } from './SessionAutoApproveToggle';
import { SessionPermissions } from '../../components/session/SessionPermissions';
import { SessionWarningBanner } from '../../components/SessionWarningBanner';
import { McpAuthBanner } from '../../components/McpAuthBanner';
import { useUiStore } from '../../lib/uiStore';
import { projectRootForDirectory } from '../../lib/worktrees';
import { useTmux } from '../../lib/useTmux';
import { useApiStore } from '../../lib/apiStore';
import { useCheckoutGitInfos } from '../../lib/useGitInfo';
import { usePlatformCapabilities, usePlatformName } from '../../lib/useCapabilities';
import {
  isSessionRunning,
  computeLiveTokens,
  mergeTokenStats,
  aggregateSessionTreeStats,
} from '../../lib/sessionStatus';
import { useSubagentTracking } from './useSubagentTracking';
import { NEW_SESSION_ID, parseNewSessionParams } from '../../lib/newSessionPath';
import { useTmuxActions } from './useTmuxActions';
import { useSessionStatus } from './useSessionStatus';
import { useSidebarSessions } from './useSidebarSessions';
import { useSidebarProjectGroups } from './useSidebarProjectGroups';
import { useSessionCapabilities } from './useSessionCapabilities';
import { useComposerModel } from './useComposerModel';
import { useSessionCreation } from './useSessionCreation';
import { usePromptHandlers } from './usePromptHandlers';
import { usePromptSync } from './usePromptSync';
import { useSessionSeen } from './useSessionSeen';
import { useSessionShortcuts } from './useSessionShortcuts';
import { usePaletteCommands } from './usePaletteCommands';
import { SseStatusIndicator } from './SseStatusIndicator';
import { SessionSyncIndicator } from './SessionSyncIndicator';
import { remoteLog } from '../../lib/remoteLog';
import { useUnreadMarker } from './useUnreadMarker';
import { sessionWarningKey, useSessionWarnings } from './useSessionWarnings';
import { useThreadBoundaryRecovery } from './useThreadBoundaryRecovery';
import { SessionToasts } from './SessionToasts';
import { useSessionToasts } from './useSessionToasts';
import { SessionActionBar } from './SessionActionBar';
import { MobileHeaderControls } from './MobileHeaderControls';
import { StatusBadge } from '../../components/StatusBadge';
import { useMobilePanel, useSessionOverlayViewport } from './useMobilePanel';
import { useIsPhone } from '../../lib/useIsPhone';
import type { MessageJumpHistory, SessionModal } from './SessionModals';
import { SessionComposerSlot, SessionPromptSlot } from './SessionComposerSlot';
import { FactoryPlanApproval } from '../../components/FactoryPlanApproval';
import { FactorySessionRecovery } from '../../components/FactorySessionRecovery';
import { useBetaFeatures } from '../../lib/betaFeatures';
import { useDocumentVisible, usePanelOpen, usePanelVisible } from '../../lib/usePanelVisible';
import { SessionEmptyDetail, SessionLoadError } from './SessionStatusViews';
import { useSidebarHintFocus } from './useSidebarHintFocus';
import { useSessionActions } from './useSessionActions';
import { useCommitSourceJump, useCommitSourceState } from './useCommitSourceJump';
import { useMessageQueue } from '../../lib/useMessageQueue';
import { useAsides } from '../../lib/useAsides';
import { continueAside } from '../../lib/continueAside';
import { asideName, AsidesContext, type AsideDraft } from '../../lib/asides';
import { InlineAlert } from '../../components/InlineAlert';
import { platformMessageCount, useSession } from './useSession';
import { useAsideSeek } from './useAsideSeek';
import { inUnloadedHistory } from '../../lib/historyGap';
import { usePendingSend } from './usePendingSend';
import { StartProgress } from './StartProgress';
import { useStartHandoff } from './startHandoffs';
import { useSessionLaunchTimeline } from './useSessionLaunchTimeline';
import { ConversationLaunchContext } from '../../components/assistant/ConversationLaunchContext';
import { useFailedSendRehydrate } from './useFailedSendRehydrate';
import { useAutoApprove } from '../../lib/useAutoApprove';
import { SkeletonLines } from '../../components/Skeleton';
import { PreviewOwnerContext, PreviewSessionContext } from '../../lib/previews';
import { ExploreLinksContext } from '../../lib/exploreLinks';
import { SkillMentions } from '../../components/assistant/SkillMention';
import { useSessionCommands } from '../../components/assistant/useSlashMenu';
import { LinkedFileExplorer } from '../../components/LinkedFileExplorer';
import { countRender, markSessionSwitchRendered, markSessionSwitchStart } from '../../lib/perfMonitor';
import { PerfProfiler } from '../../components/PerfProfiler';
import { useMountOnFirstOpen } from '../../lib/useMountOnFirstOpen';
import { subscribeBackendDraftSync } from '../../lib/backendConversationDrafts';

const RightPanel = lazyComponent(() => import('../../components/RightPanel').then(m => m.RightPanel), 'Loading details…', 'session-details');
const SessionSidebar = lazyComponent(() => import('./SessionSidebar').then(m => m.SessionSidebar), 'Loading sessions…', 'session-sidebar');
const SessionModals = lazyComponent(() => import('./SessionModals').then(m => m.SessionModals), 'Loading dialog…', 'session-dialogs');
const NewConversation = lazyComponent(() => import('./NewConversation').then(m => m.NewConversation), 'Loading draft…', 'new-conversation');

/** Memory bound on the in-memory message list. */
const MAX_RETAINED_MESSAGES = 200;
const TRIMMED_RETAINED_MESSAGES = 150;
const READ_ONLY_HINT = 'This conversation was started outside Ocman and is read-only in Ocman. Start a new conversation to continue.';
const ALL_MESSAGES_LIMIT = 2_147_483_647;

/**
 * Props for the inner SessionDetail component.
 *
 * `id` is threaded from the wrapper in `./index.tsx` rather than read
 * via `useParams()` here. Bypassing the param subscription forces a
 * re-render whenever the URL changes — see index.tsx for the full
 * rationale.
 */
export interface SessionDetailProps {
  id: string | undefined;
}

export function SessionDetail({ id }: SessionDetailProps) {
  const navigate = useStickyNavigate();
  const composerRef = useRef<ComposerHandle>(null);
  const openModelPicker = () => composerRef.current?.openModelPicker();
  const openAgentPicker = () => composerRef.current?.openAgentPicker();
  const [searchParams] = useSearchParams();
  const debugMode = searchParams.has('debug');
  const newConversation = id === NEW_SESSION_ID || searchParams.get('draftId') === id ? parseNewSessionParams(searchParams) : null;
  const factoryEnabled = useBetaFeatures((s) => s.factory);
  const factoryEpicID = factoryEnabled ? searchParams.get('factoryEpic') ?? '' : '';
  const [scrollToMessageBookmark, setScrollToMessageBookmark] = useState<{ sessionId: string; id: string; tick: number } | null>(null);
  const servedMessageJumpRef = useRef(0);
  const sidebarScope = `${id ?? ''}:${searchParams.get('platform') ?? ''}`;
  const [sidebarScroll, setSidebarScroll] = useState({ scope: sidebarScope, tick: 0 });
  if (sidebarScroll.scope !== sidebarScope) setSidebarScroll({ scope: sidebarScope, tick: 0 });
  const commitSource = useCommitSourceState();
  const commitSourceJump = commitSource.jump;
  // Route changes must win over in-flight streaming work. flushSync
  // forces React Router's location update to commit immediately so
  // the SSE lifecycle (keyed off the route id) tears down before
  // any further work races the click.
  const navigateToSession = useCallback((nextId: string, replace = false, platform?: string) => {
    markSessionSwitchStart(nextId, !!useApiStore.getState().getCachedSession(nextId));
    flushSync(() => {
      navigate(`/session/${nextId}${platform ? `?platform=${encodeURIComponent(platform)}` : ''}`, { replace });
    });
  }, [navigate]);

  const { mobilePanel, toggleMobileSidebar, toggleMobileDetails, closeMobilePanel } = useMobilePanel(id);
  const sessionOverlayViewport = useSessionOverlayViewport();
  const { openFromHint, focusSidebar } = useSidebarHintFocus(sessionOverlayViewport && mobilePanel === 'sidebar', toggleMobileSidebar);
  const phone = useIsPhone();
  useEffect(() => { if (searchParams.has('notification')) closeMobilePanel(); }, [searchParams, closeMobilePanel]);
  const sidebarVisible = usePanelVisible(mobilePanel === 'sidebar');
  const mountSidebar = useMountOnFirstOpen(!phone || mobilePanel === 'sidebar');
  useEffect(subscribeBackendDraftSync, []);
  const detailsVisible = usePanelOpen(mobilePanel === 'details');
  const documentVisible = useDocumentVisible();
  // Selecting a session from the drawer should reveal the conversation.
  // The drawer click path closes synchronously here (no flicker frame);
  // useMobilePanel's id-keyed effect covers every other navigation source
  // (command palette, auto-redirect, closed-session reopen).
  const navigateFromSidebar = useCallback((nextId: string, platform?: string) => {
    const phoneOverlay = mobilePanel !== null && phone;
    if (nextId === id && (!platform || platform === searchParams.get('platform'))) {
      return mobilePanel !== null ? closeMobilePanel() : setSidebarScroll(previous => ({ scope: sidebarScope, tick: previous.tick + 1 }));
    }
    if (!phoneOverlay) closeMobilePanel();
    navigateToSession(nextId, phoneOverlay, platform);
  }, [mobilePanel, phone, id, searchParams, sidebarScope, closeMobilePanel, navigateToSession]);

  // The new SSE pipeline. Owns the EventSource, the reducer, the
  // initial fetch + reload + loadMore, the cache mirror, and the
  // memory bound. Returns the rendered view plus a small set of
  // lifecycle signals.
  const protectedMessageId = scrollToMessageBookmark && scrollToMessageBookmark.sessionId === id
    ? scrollToMessageBookmark.id
    : commitSourceJump && commitSourceJump.sessionId === id ? commitSourceJump.messageId : null;
  const view = useSession(newConversation ? NEW_SESSION_ID : id, {
    platform: searchParams.get('platform') || undefined,
    debug: debugMode,
    maxMessages: MAX_RETAINED_MESSAGES,
    trimTo: TRIMMED_RETAINED_MESSAGES,
    protectedMessageId,
  });
  const {
    session,
    messages,
    parts,
    pendingPermission,
    pendingQuestion,
    checkingPermissionId,
    judgeStartsAt,
    judgeReasoning,
    status: sseStatus,
    loading,
    loadingMore,
    loadError,
    totalMessages,
    sseReconnecting,
    sseNextRetryAt,
    retryNow: sseRetryNow,
    sseDebugEvents,
    changesDirtyTick,
    reload,
    refresh,
    loadMore,
    hydrateHistory,
    clearPrompt,
    setPendingPermission,
    setPendingQuestion,
    patchSession,
    movedTo,
  } = view;
  const dockSessionId = session?.id ?? newConversation?.draftId;
  // Old links to a platform session that joined a conversation open the conversation.
  useEffect(() => {
    if (!movedTo) return;
    const query = new URLSearchParams(searchParams);
    query.set('platform', movedTo.platform);
    navigate(`/session/${encodeURIComponent(movedTo.id)}?${query}`, { replace: true });
  }, [movedTo, searchParams, navigate]);

  // Display in-flight sends until the server message reaches the thread.
  const pending = usePendingSend(id);
  // A conversation just started here keeps its prompt and steps on screen
  // until the first message lands, instead of flashing an empty thread.
  const startHandoff = useStartHandoff(id, session?.id, messages, parts);
  const launchTimeline = useSessionLaunchTimeline(id, messages, parts, totalMessages > messages.length);
  // Auto-clear pending when SSE delivers the real user message.
  // Runs in an effect (not render) so the pending → null setState
  // is properly batched and React doesn't see a setState during
  // another component's render phase. observeMessages reads only refs,
  // so React Compiler keeps it stable and the effect only re-runs
  // when messages itself changes identity (i.e., a real SSE
  // update).
  const observeMessages = pending.observeMessages;
  useEffect(() => {
    observeMessages(messages, parts);
  }, [messages, parts, observeMessages]);

  const { showCommitSource, commitSourceStatus } = useCommitSourceJump(commitSource, {
    id, session, messages, parts, hydrateHistory, closeMobilePanel,
  });

  const { firstUnreadMessageId } = useUnreadMarker(session, messages);
  const { visibleSessionWarnings, dismissSessionWarning } = useSessionWarnings(session);

  const handleScrollToMessageBookmark = (bookmark: MessageBookmark) => {
    closeMobilePanel();
    const updateScrollRequest = () => {
      setScrollToMessageBookmark((current) => ({
        sessionId: bookmark.sessionId,
        id: bookmark.id,
        tick: (current?.tick ?? 0) + 1,
      }));
    };
    if (bookmark.sessionId === id) {
      updateScrollRequest();
      return;
    }
    flushSync(() => {
      updateScrollRequest();
      navigate(`/session/${bookmark.sessionId}`);
    });
  };

  const sseActive = sseStatus === 'live';

  // Capability flags for the owning platform.
  const caps = usePlatformCapabilities(session?.platform);
  // Launching cannot make a read-only session writable.
  const liveConnectionHint = session?.readOnly ? undefined : caps.liveConnectionHint;
  const platformName = usePlatformName(session?.platform);
  const commands = useSessionCommands(session?.id, session?.platform, session?.liveConnection);

  // Per-session capability state — port availability, agent
  // catalog, model picker, selected model/agent/reasoning.
  const {
    portAvailable,
    setPortAvailable,
    portAvailableRef,
    agentsLoaded,
    agents,
    modelOptions,
    modelEntries,
    selectedModel,
    setSelectedModel,
    selectedAgent,
    setSelectedAgent,
    selectedReasoning,
    setSelectedReasoning,
    refreshModels,
    reloadCapabilities,
    handleToggleFavorite,
  } = useSessionCapabilities({
    id,
    platform: session?.platform,
    liveConnection: session?.liveConnection ?? false,
    directory: session?.directory,
    sessionLoaded: !!id && session?.id === id,
  });

  // SSE connectivity by itself is not enough to enable the composer:
  // mocked/test EventSource endpoints and read-only event streams can
  // open even when the platform reports `liveConnection=false`. Keep
  // the composer gate tied to the session's write-capable live
  // connection bit; that bit is still mirrored into portAvailable by
  // useSessionCapabilities when the platform reports it.
  useEffect(() => {
    if (sseActive && session?.liveConnection) setPortAvailable(true);
  }, [sseActive, session?.liveConnection, setPortAvailable]);

  // Subagent tracking — inline sub-session output for task tools.
  const { taskLiveOutput } = useSubagentTracking(parts, id);
  useSessionSeen({ session, patchSession, detailReady: view.historyReady });

  // Sidebar state, archive/pin handlers and archived toggle.
  const openProjectSessionPalette = useUiStore((state) => state.openProjectSessionPalette);
  const abortControllerRef = useRef<AbortController | null>(null);
  const resetSessionIdRef = useRef<string | undefined>(undefined);
  const {
    recentSessions,
    recentSessionsRef,
    loadRecentSessions,
    loadingRecentSessions,
    archivingSessionIds,
    archiveError,
    showArchivedRecent,
    setShowArchivedRecent,
    handleArchiveSession,
    handlePinSession,
  } = useSidebarSessions({
    enabled: sidebarVisible,
    id: newConversation ? undefined : id,
    // Fall back to the URL id so the sidebar's initial load fires even
    // when no session resolves (the `new` sentinel after archiving the
    // last one) — session?.id would be undefined and skip the load.
    sessionId: session?.id ?? id,
    abortSignalRef: abortControllerRef,
    navigate,
  });
  const sessionTree = view.sessionTree;
  const childStatuses = useMemo(() => new Map(sessionTree.map((child) => [child.id, child.status])), [sessionTree]);
  const loadNavigationSessions = async () => {
    if (!sidebarVisible || recentSessionsRef.current.length === 0) {
      await loadRecentSessions(abortControllerRef.current?.signal, true);
    }
  };
  const parentSession = session?.parentId
    ? sessionTree.find((candidate) => candidate.id === session.parentId)
      ?? recentSessions.find((candidate) => candidate.id === session.parentId)
    : undefined;
  const promptSessionIds = useMemo(() => {
    const ids = new Set(id ? [id] : []);
    for (let added = true; added;) {
      added = false;
      for (const candidate of sessionTree) {
        if (!candidate.parentId || !ids.has(candidate.parentId) || ids.has(candidate.id)) continue;
        ids.add(candidate.id);
        added = true;
      }
    }
    return [...ids];
  }, [id, sessionTree]);
  const siblingGitInfos = useCheckoutGitInfos(recentSessions, sidebarVisible);
  const {
    bookmarkedMessageIds,
    selectedMessageBookmarkKey,
    messageBookmarkGroups,
    handleToggleMessageBookmark,
    handleRemoveMessageBookmark,
  } = useMessageBookmarks({ id, session, messages, parts, recentSessions });

  // Tmux state.
  const tmux = useTmux();
  const toasts = useSessionToasts();
  const { setShowRenameToast, setRestartToastMessage, setSendRetryDelaySeconds } = toasts.setters;
  // A failed OpenCode launch surfaces via the restart toast, so the user
  // isn't left with a button that appears to do nothing.
  const tmuxActions = useTmuxActions(tmux, session?.directory, setRestartToastMessage, {
    reload,
    isLive: () => portAvailableRef.current,
    remoteId: session?.remoteId,
  });
  const {
    pendingTmuxSession,
    pickerPos,
    pickerRef,
    handleClientSelect,
    handleLaunchOpencode,
    launchingOpencode,
    handleTmuxShortcut,
  } = tmuxActions;

  // Prompt-handler hook (POSTs the replies, manages in-flight flags
  // and per-prompt error messages). Routes the post-success clear
  // through the reducer's clearPrompt action.
  const {
    visiblePermission,
    visibleQuestion,
    answeringPermission,
    permissionError,
    setPermissionError,
    answeringQuestion,
    questionError,
    handlePermissionReply,
    handleQuestionReply,
    handleQuestionReject,
  } = usePromptHandlers({
    session,
    portAvailable,
    caps,
    pendingPermission,
    pendingQuestion,
    clearPrompt,
  });

  // Auto-approve enabled/disabled state. The actual judge runs server-side;
  // checking/approval state arrives via SSE (ocman.permission.checking and
  // ocman.permission.auto-approved) and is reflected through the reducer.
  const canAutoApprove = caps.autoApprove && !!session && !session.readOnly;
  const autoApprove = useAutoApprove({
    sessionId: session?.id ?? '',
    capable: canAutoApprove,
  });

  // Whether the backend judge is currently evaluating the pending permission.
  const autoApproveChecking =
    pendingPermission !== null &&
    checkingPermissionId === pendingPermission.permissionId;

  // Toast / modal state.
  // At most one session dialog is open at a time.
  const [openModal, setOpenModal] = useState<SessionModal | null>(null);
  const closeModal = () => setOpenModal(null);
  const [messageJumpHistory, setMessageJumpHistory] = useState<MessageJumpHistory | null>(null);

  const archiveSession = api.archiveSession;

  const sidebarWidth = useUiStore((state) => state.sidebarWidth);

  // Per-session-change side effects: rehydrate failed sends and reset
  // model/agent selection.
  // The view reducer + cache seed are handled inside useSession.
  // The setState calls below are intentional resets keyed on
  // `id`; they're the canonical "reset state on key change" pattern
  // and can't be expressed as derived state.
  /* eslint-disable react-hooks/set-state-in-effect */
  useEffect(() => {
    abortControllerRef.current?.abort();
    const controller = new AbortController();
    abortControllerRef.current = controller;

    if (resetSessionIdRef.current !== id) {
      resetSessionIdRef.current = id;
      setSelectedModel('');
      setSelectedAgent('');
      setSelectedReasoning('');
    }

    // The model catalog is a query of its own.

    return () => controller.abort();
  }, [id, setSelectedAgent, setSelectedModel, setSelectedReasoning]);
  /* eslint-enable react-hooks/set-state-in-effect */

  const { failedSends, setFailedSends } = useFailedSendRehydrate({
    id,
    sessionLoaded: !!session,
    messages,
    parts,
    pending,
  });

  usePromptSync({
    id,
    session,
    parts,
    recentSessions,
    portAvailable,
    pushPrompts: caps.pushPrompts ?? false,
    promptSessionIds,
    pendingPermission,
    pendingQuestion,
    clearPrompt,
    setPendingPermission,
    setPendingQuestion,
    setPermissionError,
  });

  // Aggregate token/cost stats.
  const liveTokens = computeLiveTokens(messages);
  const tokenStats = mergeTokenStats(session, liveTokens);
  const sessionTreeStats = session ? aggregateSessionTreeStats(
    session,
    [...sessionTree, ...recentSessions],
    tokenStats,
  ) : undefined;

  const {
    activeAgent,
    activeModel,
    composerModels,
    handleModelChange,
    handleAgentChange,
    adoptPlatform,
  } = useComposerModel({
    id,
    session,
    messages,
    parts,
    modelOptions,
    agents,
    setSelectedModel,
    setSelectedAgent,
    setSelectedReasoning,
  });

  const { handleNewSession, handleNewChildSession, handleCompact } = useSessionCreation({
    session,
    newConversation,
    portAvailable,
    caps,
    selectedModel,
    activeModel,
    selectedAgent,
    activeAgent,
    setSelectedAgent,
    navigate,
    onError: setRestartToastMessage,
  });

  // Kept in sync with `isRunning` (computed below) so handleShell can
  // decide whether to queue a `!`-prefixed shell command. The ref
  // breaks the ordering cycle: useSessionActions runs before
  // `isRunning` exists, but only reads the ref at call time.
  const isRunningRef = useRef(false);

  // Latest transcript, mirrored into refs so `/export` can read it
  // without re-binding handleCommand on every message/part update.
  const messagesRef = useRef(messages);
  const partsRef = useRef(parts);
  useEffect(() => {
    messagesRef.current = messages;
    partsRef.current = parts;
  }, [messages, parts]);

  // Follow-up message queue (#58): prompts submitted while the agent is
  // mid-turn queue server-side and drain one per turn. Shared across
  // clients via the ocman.queue.updated broadcast (reliable full-state).
  const { queue: queuedMessages, refresh: refreshMessageQueue, remove: removeQueuedMessage, move: moveQueuedMessage } =
    useMessageQueue(session?.id, session?.platform);

  const asides = useAsides(session?.id, session?.platform, !!caps.asides, !!session?.remoteId);
  const [asideTarget, setAsideTarget] = useState<{ thread: string; number: number } | null>(null);
  const asideThread = `${session?.platform}:${session?.id}`;
  // Numbers repeat between conversations, so a target only counts in its own.
  const asideScroll = asideTarget?.thread === asideThread ? asideTarget : null;
  const shownIdRef = useRef<string | undefined>(undefined);
  useLayoutEffect(() => {
    shownIdRef.current = id;
    return () => { shownIdRef.current = undefined; };
  }, [id]);
  const asidesContext = useMemo(() => ({ ...asides.context,
    onUse: caps.composer ? (number: number) => composerRef.current?.appendText?.(`@${asideName(number)} `) ?? 'The message box is not available right now.' : undefined,
    onContinue: caps.composer && session ? async (number: number) => {
      const started = await continueAside(session, number);
      if (shownIdRef.current !== id) return; // the user went elsewhere; it waits in the sidebar
      navigateToSession(started.sessionId, false, started.platform);
    } : undefined }), [asides.context, caps.composer, session, id, navigateToSession]);
  // A reply can target a card from before the loaded history.
  const asideAskedAt = asides.context.byNumber.get(asideScroll?.number ?? 0)?.askedAt;
  const asideNotLoaded = asideAskedAt !== undefined && inUnloadedHistory(asideAskedAt, view.oldestStoredAt, view.historyGap);
  const asideSeek = useAsideSeek(asideScroll, asideAskedAt, !asideNotLoaded, view.historyReady ? view.seekReadingPosition : undefined);
  const handleAside = async (draft: AsideDraft) => {
    const number = await asides.ask(draft);
    if (number) setAsideTarget({ thread: asideThread, number });
  };

  const {
    awaitingAssistantResponse,
    setAwaitingAssistantResponse,
    handleSend,
    handleRetrySend,
    handleDismissFailedSend,
    handleShell,
    handleAbort,
    handleVSCodeShortcut,
    handleCommand,
    queuedShellCommand,
    cancelQueuedShell,
    flushQueuedShell,
  } = useSessionActions({
    session,
    routeSessionId: id,
    portAvailable,
    caps,
    pendingPermission,
    pendingQuestion,
    selectedModel,
    selectedAgent,
    selectedReasoning,
    activeAgent,
    recentSessionsRef,
    loadNavigationSessions,
    messagesRef,
    partsRef,
    isRunningRef,
    failedSends,
    setFailedSends,
    pending,
    navigate,
    navigateToSession,
    handleCompact,
    handleNewSession,
    handleTmuxShortcut,
    openModal: setOpenModal,
    ...toasts.setters,
    reloadCapabilities,
    refreshThread: reload,
    reconcileThread: refresh,
    refreshMessageQueue,
  });


  // Alt+J / Alt+K: follow the sidebar's displayed order and filters.
  const navigationSessionRef = useSyncRef(session);
  const reportNavigationError = toasts.setters.setRestartToastMessage;
  const jumpToSession = async (direction: 1 | -1) => {
    const signal = abortControllerRef.current?.signal;
    try { await loadNavigationSessions(); }
    catch (error) {
      if (!signal?.aborted && navigationSessionRef.current?.id === id) reportNavigationError(`Could not load session navigation: ${error instanceof Error ? error.message : 'Unknown error'}`);
      return;
    }
    if (signal?.aborted || navigationSessionRef.current?.id !== id) return;
    const sessions = sidebarNavigableSessions(recentSessionsRef.current);
    const currentIndex = sessions.findIndex((s) => s.id === id);
    if (currentIndex === -1) return;
    const target = sessions[currentIndex + direction];
    if (target) navigateToSession(target.id);
  };

  // Refs for the palette dispatcher / shortcut handlers.
  usePaletteCommands({
    sessionRef: useSyncRef(session),
    archiveSessionRef: useSyncRef(archiveSession),
    navigateRef: useSyncRef(navigate),
    portAvailableRef,
    capsRef: useSyncRef(caps),
    selectedModelRef: useSyncRef(selectedModel),
    activeModelRef: useSyncRef(activeModel),
    tmux,
    setSelectedReasoning,
    openModal: setOpenModal,
    openModelPicker,
    openAgentPicker,
  });

  useSessionShortcuts({
    session,
    jumpToSession,
    handleVSCodeShortcut,
    handleNewSession,
    handleNewChildSession,
    openModelPicker,
    openMessageJumpPicker: () => {
      setOpenModal('jump');
      if (!session) return;
      void api.session(session.id, ALL_MESSAGES_LIMIT, 0, undefined, session.platform)
        .then((detail) => {
          const messageIds = new Set(detail.messages.map((message) => message.id));
          const partIds = new Set(detail.parts.map((part) => part.id));
          setMessageJumpHistory({
            sessionId: session.id,
            messages: [...detail.messages, ...messages.filter((message) => !messageIds.has(message.id))],
            parts: [...detail.parts, ...parts.filter((part) => !partIds.has(part.id))],
            storedIds: storedMessageIds(detail),
          });
        })
        .catch((error) => remoteLog.error('Failed to load message jump history', error));
    },
  });

  countRender('SessionDetail');
  // Perf monitoring: a switch has painted once the new thread is rendered.
  useEffect(() => {
    if (id && session?.id === id && !loading) markSessionSwitchRendered(id);
  }, [id, session?.id, loading]);

  const hasMore = platformMessageCount(messages) < totalMessages;
  const lastMsg = messages.length > 0 ? messages[messages.length - 1] : null;
  const sessionId = session?.id;
  const permissionControl = <>
    {caps.permissionRules && session?.permissionRules !== false && portAvailable && sessionId && <PermissionModeLock sessionId={sessionId} />}
    {canAutoApprove && <SessionAutoApproveToggle key={sessionId} autoApprove={autoApprove} />}
  </>;
  const showSseNotice = portAvailable && !sseActive;
  const showSseDebug = debugMode && sseDebugEvents.length > 0;

  useEffect(() => {
    setAwaitingAssistantResponse(false);
  }, [id, setAwaitingAssistantResponse]);

  // Clear "awaiting first assistant response" once the turn visibly
  // advances or terminates.
  useEffect(() => {
    if (lastMsg?.data?.role === 'assistant') {
      setAwaitingAssistantResponse(false);
      return;
    }
    if (session?.status === 'done' || session?.status === 'error') {
      setAwaitingAssistantResponse(false);
    }
  }, [lastMsg, session?.status, setAwaitingAssistantResponse]);

  const hasPendingPrompt = visiblePermission !== null || visibleQuestion !== null;
  const lastEntry = messages.at(-1);
  const unansweredPrompt = view.historyReady && !hasPendingPrompt && session?.status === 'done' && session.liveConnection
    && !session.pendingPermission && !session.pendingQuestion && lastEntry?.data.role === 'user'
    && lastEntry.timeCreated === session.lastUserPromptAt && lastEntry.timeCreated > (session.lastTurnCompletedAt ?? 0);
  const showPendingPrompt = !!(visiblePermission && caps.respondPermission || visibleQuestion && portAvailable && caps.respondQuestion);
  const isRunning = isSessionRunning(lastMsg, session?.status, awaitingAssistantResponse);

  // Keep the ref handleShell reads in sync, and flush any queued
  // shell command when the assistant turn finishes (true → false).
  useEffect(() => {
    isRunningRef.current = isRunning;
    if (!isRunning) flushQueuedShell();
  }, [isRunning, flushQueuedShell]);

  const { displayStatus, liveTokensPerSecond } = useSessionStatus({
    lastMsg,
    messages,
    parts,
    taskLiveOutput,
    sessionStatus: session?.status,
    awaitingAssistantResponse,
    isRunning,
    pendingPermission: visiblePermission,
    pendingQuestion: visibleQuestion,
  });
  // No status mirror into recentSessions. `displayStatus` layers a send
  // affordance and the errored-tail signal on top of the reported
  // status, and writing it into shared state let a page-local view
  // overwrite the authoritative value for every other consumer of the
  // row. The sidebar already gets the settled status straight from the
  // `ocman.session.changed` patch (see useSidebarSessions); the active
  // row layers those on for display only.

  // Flag for the composer's "launch session" button. A directory is
  // required: the launch endpoint rejects an empty path and
  // handleLaunchOpencode returns without one, so the button would be dead.
  const launchHintActive = !portAvailable && !hasPendingPrompt && tmux.available
    && !!liveConnectionHint && !!session?.directory;

  // Project membership for the sidebar filter and move dialog.
  const {
    allProjects,
    sidebarProjectGroups,
  } = useSidebarProjectGroups({ activeProject: newConversation ?? undefined, recentSessions, enabled: sidebarVisible || (openModal === 'move' && documentVisible) });

  const newSessionDirectory = session?.directory ?? newConversation?.directory ?? '';
  const newSessionOwner = session?.remoteId ?? newConversation?.remoteId;
  const newFromSidebar = useCallback(() => openProjectSessionPalette(
    projectRootForDirectory(newSessionDirectory) || undefined, newSessionOwner,
  ), [openProjectSessionPalette, newSessionDirectory, newSessionOwner]);

  const sessionConversationView = useSessionConversationView(session?.id ?? '');
  const actionBar = session && (
    <SessionActionBar key={`${session.platform}:${session.id}`} sessionId={session.id} directory={session.directory} remoteId={session.remoteId || 'local'}
      inert={!!mobilePanel}
      tmuxAvailable={tmux.available} portAvailable={portAvailable} liveConnectionHint={liveConnectionHint}
      platformName={platformName} launching={launchingOpencode}
      onNewSession={() => { void handleNewSession(); }} onLaunch={() => { void handleLaunchOpencode(); }} />
  );
  const { threadBoundaryResetNonce, renderThreadBoundaryFallback } = useThreadBoundaryRecovery(id, reload, !mobilePanel && actionBar);

  return (
    <PerfProfiler id="SessionPage">
    <Toast.Provider swipeDirection="right">
      <div
        className={`session-layout${mobilePanel === 'sidebar' ? ' mobile-sidebar-open' : ''}${mobilePanel === 'details' ? ' mobile-details-open' : ''}`}
        data-testid="session-layout"
      >
        <MobileHeaderControls
          mobilePanel={mobilePanel}
          toggleMobileSidebar={toggleMobileSidebar}
          toggleMobileDetails={toggleMobileDetails}
        />
        {mountSidebar && <div className="session-sidebar-region" hidden={phone && mobilePanel !== 'sidebar'}><PerfProfiler id="SessionSidebar">
        <SessionSidebar
          filterButtonRef={focusSidebar}
          visible={!phone || mobilePanel === 'sidebar'}
          activeId={id}
          activePlatform={searchParams.get('platform') || (session?.id === id ? session?.platform : undefined)}
          sidebarWidth={sidebarWidth}
          showArchivedRecent={showArchivedRecent}
          setShowArchivedRecent={setShowArchivedRecent}
          loadingRecentSessions={loadingRecentSessions}
          recentSessions={recentSessions}
          sidebarProjectGroups={sidebarProjectGroups}
          archivingSessionIds={archivingSessionIds}
          archiveError={archiveError}
          siblingGitInfos={siblingGitInfos}
          activeDisplayStatus={displayStatus}
          debugMode={debugMode}
          pendingTmuxSession={pendingTmuxSession}
          pickerPos={pickerPos}
          pickerRef={pickerRef}
          tmux={tmux}
          onNavigateToSession={navigateFromSidebar}
          onArchiveSession={handleArchiveSession}
          onPinSession={handlePinSession}
          onNewSession={newFromSidebar}
          onClientSelect={handleClientSelect}
        />
        </PerfProfiler></div>}
        <div className="session-main" data-testid="session-main" inert={sessionOverlayViewport && mobilePanel !== null}>
          {!mobilePanel && (loading || loadError) && actionBar}
          {loading ? (
            <SkeletonLines rows={10} label="Loading conversation" testId="thread-skeleton" />
          ) : loadError ? (
            <SessionLoadError message={loadError} onRetry={() => { void reload(); }} />
          ) : newConversation && !session ? (
            <NewConversation
              key={newConversation.draftId || NEW_SESSION_ID}
              params={newConversation}
              showActions={!mobilePanel}
              composerRef={composerRef}
              navigate={navigate}
              navigateToSession={navigateToSession}
            />
          ) : id === NEW_SESSION_ID && !session ? (
            <SessionEmptyDetail onOpenSidebar={sessionOverlayViewport ? openFromHint : undefined} />
          ) : session && (
            <PerfProfiler id="Thread">
            <OcmanRuntimeProvider
              key={`${session.platform}:${session.id}`}
              compactions={view.compactions}
              asides={asides.asides}
              oldestStoredAt={view.oldestStoredAt}
              historyGap={view.historyGap}
              messages={messages}
              parts={parts}
              sessionId={session.id}
              platformId={session.platform}
              sessionStatus={session.status}
              speechConnected={view.status === 'live'}
              speechReconciled={!view._refetchRequested}
              canSend={portAvailable && caps.composer}
              pendingAgent={selectedAgent || activeAgent || undefined}
              agents={agents}
              modelEntries={modelEntries}
              taskLiveOutput={taskLiveOutput}
              projectDirectory={session.directory}
              failedSends={failedSends}
              pendingSend={pending.pending}
              onRetryFailedSend={handleRetrySend}
              onDismissFailedSend={handleDismissFailedSend}
            >
              {session.parentId && (
                <aside className="oc-parent-session-note" role="note">
                  <i className="bi bi-arrow-return-left" aria-hidden="true" />
                  <span>Child session of</span>
                  <Link to={`/session/${encodeURIComponent(session.parentId)}`}>
                    {cleanTitle(parentSession?.title) || 'Parent session'}
                  </Link>
                </aside>
              )}
              <ErrorBoundary
                name="session:thread"
                resetKey={`${session.id}:${threadBoundaryResetNonce}`}
                fallbackRender={renderThreadBoundaryFallback}
              >
                <PreviewOwnerContext.Provider value={session.remoteId || 'local'}>
                <PreviewSessionContext.Provider value={session.id}>
                <ChildStatusContext.Provider value={childStatuses}>
                <ExploreLinksContext.Provider value={Boolean(session.directory)}>
                <SkillMentions key={`${session.platform}:${session.id}`} sessionId={session.id} platform={session.platform} commands={commands}>
                <ConversationLaunchContext.Provider value={launchTimeline?.context ?? null}>
                <ConversationViewContext.Provider value={sessionConversationView}>
                <AsidesContext.Provider value={asidesContext}>
                <AssistantThread
                  scrollToAside={asideScroll}
                  asideNotLoaded={asideNotLoaded}
                  actionBar={actionBar}
                  readingKey={`${session.platform}:${session.id}`}
                  activityPromptAliases={pending.acknowledgedIds}
                  scrollToBottomTick={sidebarScroll.tick}
                  hasMore={hasMore}
                  oldestMessageId={messages[0]?.id}
                  loadingMore={loadingMore}
                  onLoadMore={view.historyReady ? loadMore : undefined}
                  seekReadingPosition={view.historyReady ? view.seekReadingPosition : undefined}
                  readingGap={view.loadReadingGap}
                  readingGapError={view.readingGapError}
                  bookmarkedMessageIds={bookmarkedMessageIds}
                  onToggleMessageBookmark={handleToggleMessageBookmark}
                  scrollToMessageId={scrollToMessageBookmark?.sessionId === session.id ? scrollToMessageBookmark.id : null}
                  scrollToMessageTick={scrollToMessageBookmark?.sessionId === session.id ? scrollToMessageBookmark.tick : 0}
                  servedMessageJumpRef={servedMessageJumpRef}
                  scrollToToolCall={commitSourceJump?.sessionId === session.id && commitSourceJump.platformId === session.platform ? commitSourceJump : null}
                  empty={launchTimeline?.empty || startHandoff && <StartProgress platform={session.platform} prompt={startHandoff.prompt} images={startHandoff.images} steps={startHandoff.steps} />}
                  composer={(
                    <>
                    <div className="oc-composer-notices" data-testid="composer-notices" tabIndex={0} role="region" aria-label="Conversation status">
                      {session.status === 'limited' && <StatusBadge status={session.status} resetsAt={session.resetsAt} />}
                      <SessionSyncIndicator
                        refreshing={view.refreshing}
                        refreshError={view.refreshError}
                        onRetry={() => { void view.refresh(); }}
                      />
                      {showSseNotice && (
                        <SseStatusIndicator
                          active={sseActive}
                          reconnecting={sseReconnecting}
                          nextRetryAt={sseNextRetryAt}
                          onRetryNow={sseRetryNow}
                        />
                      )}
                      {asideSeek.failed && asideScroll && <InlineAlert compact tone="warning" onRetry={asideSeek.retry}>Older messages could not be loaded, so {asideName(asideScroll.number)} is out of view.</InlineAlert>}
                      {asides.failed && <InlineAlert compact tone="warning" onRetry={() => { void asides.reload(); }}>Side questions could not be loaded.</InlineAlert>}
                      {session.notice && (
                        <RateLimitBanner
                          key={session.id}
                          notice={session.notice}
                          onChangeModel={caps.composer && !hasPendingPrompt ? openModelPicker : undefined}
                        />
                      )}
                    </div>
                    <SessionComposerSlot
                      childSession={!!session.parentId}
                      onAdoptPlatform={adoptPlatform}
                      sessionId={session.id}
                      platformId={session.platform}
                      directory={session.directory}
                      remoteId={session.remoteId}
                      firstUnreadMessageId={firstUnreadMessageId}
                      onJumpToUnread={(messageId) => setScrollToMessageBookmark({
                        sessionId: session.id,
                        id: messageId,
                        tick: Date.now(),
                      })}
                      pendingPrompt={showPendingPrompt}
                      composer={caps.composer ? {
                        composerRef,
                        onSend: handleSend,
                        onRetryChange: setSendRetryDelaySeconds,
                        onAside: handleAside,
                        onCommand: handleCommand,
                        onShell: handleShell,
                        shellExec: caps.shellExec,
                        queuedShellCommand,
                        onCancelQueuedShell: cancelQueuedShell,
                        queuedMessages,
                        onRemoveQueuedMessage: removeQueuedMessage,
                        onMoveQueuedMessage: moveQueuedMessage,
                        onAbort: handleAbort,
                        isRunning,
                        suggestedPrompt: view.suggestedPrompt,
                        footerStatus: (
                          <SessionBackgroundTasksNotice key={`${session.platform}:${session.id}`} count={view.backgroundTaskCount ?? 0} tasks={view.backgroundTasks}
                            sessionId={session.id} platform={session.platform} canStop={!!caps.backgroundTaskStop && portAvailable} canClassify={!!caps.backgroundTaskLifecycle && portAvailable} />
                        ),
                        disabled: !portAvailable || hasPendingPrompt,
                        disabledHint: hasPendingPrompt
                          ? 'Respond to the pending prompt above before sending a new message.'
                          : session.readOnly ? READ_ONLY_HINT : liveConnectionHint,
                        disabledLabel: session.readOnly && !hasPendingPrompt ? 'Read-only' : undefined,
                        models: composerModels,
                        modelEntries,
                        selectedModel,
                        onModelChange: handleModelChange,
                        onToggleFavorite: handleToggleFavorite,
                        onRefreshModels: refreshModels,
                        activeAgent,
                        selectedAgent,
                        onAgentChange: handleAgentChange,
                        agents,
                        agentsLoaded,
                        contextTokens: session.reportedUsage?.used ?? session.contextTokenCount,
                        contextLimit: session.reportedUsage?.size,
                        reportedCost: session.reportedUsage?.cost,
                        activeDurationMs: session.activeDurationMs,
                        timeCreated: session.timeCreated,
                        durationMs: session.durationMs,
                        sessionId: session.id,
                        commands,
                        tokensPerSecond: liveTokensPerSecond ?? undefined,
                        tokenStats,
                        estimatedCost: sessionTree.find((item) => item.id === session.id && item.platform === session.platform)?.totalEstCost ?? session.totalEstCost,
                        sessionTreeStats,
                        selectedReasoning,
                        onReasoningChange: setSelectedReasoning,
                        onLaunchRequest: launchHintActive ? () => { void handleLaunchOpencode(); } : undefined,
                        launching: launchingOpencode,
                        directory: session.directory,
                        remoteId: session.remoteId,
                        remoteName: session.remoteName,
                        remoteStale: session.stale,
                        permissionControl,
                      } : null}
                    />
                    </>
                  )}
                  footer={factoryEpicID || session.factoryAttemptId || showPendingPrompt || showSseDebug || unansweredPrompt ? (
                    <>
                      {unansweredPrompt && <div role="status" className="oc-thread-error-note">The turn ended without a reply. The agent did not report an error.</div>}
                      {factoryEnabled && <ErrorBoundary name="session:factory" inline resetKey={session.id}>
                        <FactoryPlanApproval epicID={factoryEpicID} platformID={session.platform} sessionID={session.id} />
                        {session.factoryAttemptId && <FactorySessionRecovery key={`${session.platform}/${session.id}`} platformID={session.platform} sessionID={session.id} />}
                      </ErrorBoundary>}
                      {showSseDebug && (
                        <details className="oc-sse-debug">
                          <summary>SSE debug ({sseDebugEvents.length})</summary>
                          <div className="oc-sse-debug-list">
                            {[...sseDebugEvents].reverse().map((evt, idx) => (
                              <div key={evt.at + ':' + idx} className="oc-sse-debug-item">
                                <span className="oc-sse-debug-meta">{new Date(evt.at).toLocaleTimeString()} [{evt.event}]</span>
                                <pre className="oc-sse-debug-data">{evt.data}</pre>
                              </div>
                            ))}
                          </div>
                        </details>
                      )}
                      <ErrorBoundary name="session:prompt" inline resetKey={session.id}>
                        <SessionPromptSlot
                          permission={visiblePermission && caps.respondPermission ? {
                            permission: visiblePermission,
                            onReply: handlePermissionReply,
                            disabled: answeringPermission,
                            error: permissionError,
                            autoApproveCapable: canAutoApprove && autoApprove.readable,
                            autoApproveEnabled: autoApprove.enabled,
                            autoApproveChecking,
                            judgeStartsAt,
                            judgeReasoning,
                            onEnableAutoApprove: autoApprove.ready ? () => autoApprove.setEnabled(true) : undefined,
                          } : null}
                          question={pendingQuestion && portAvailable && caps.respondQuestion ? {
                            question: pendingQuestion,
                            onReply: handleQuestionReply,
                            onReject: handleQuestionReject,
                            disabled: answeringQuestion,
                            error: questionError,
                          } : null}
                          questionHidden={visibleQuestion === null}
                        />
                      </ErrorBoundary>
                    </>
                  ) : undefined}
                />
                </AsidesContext.Provider>
                </ConversationViewContext.Provider>
                </ConversationLaunchContext.Provider>
                </SkillMentions>
                </ExploreLinksContext.Provider>
                </ChildStatusContext.Provider>
                </PreviewSessionContext.Provider>
                </PreviewOwnerContext.Provider>
              </ErrorBoundary>
              {session.directory && <LinkedFileExplorer dir={session.directory} remoteId={session.remoteId || 'local'} />}
              <SessionPermissions key={`${session.platform}/${session.id}`} sessionId={session.id} platform={session.platform} />
              {openModal && <SessionModals
                session={session}
                messages={messages}
                parts={parts}
                allProjects={allProjects}
                recentSessions={recentSessions}
                messageJumpHistory={messageJumpHistory}
                pending={pending}
                forkAtMessage={!!caps.forkAtMessage}
                openModal={openModal}
                onClose={closeModal}
                onOpen={setOpenModal}
                patchSession={patchSession}
                navigateToSession={navigateToSession}
                hydrateHistory={hydrateHistory}
                onRenamed={() => setShowRenameToast(true)}
                onScrollToMessage={(messageId) => setScrollToMessageBookmark({
                  sessionId: session.id,
                  id: messageId,
                  tick: Date.now(),
                })}
              />}
            </OcmanRuntimeProvider>
            </PerfProfiler>
          )}
          {(session ?? newConversation) && (
            <SessionTerminalDock
              // Scope visibility to the conversation and terminal calls to its host and directory.
              key={`terminal:${dockSessionId ?? ''}:${session?.remoteId ?? newConversation?.remoteId ?? 'local'}:${session?.directory ?? newConversation?.directory}`}
              sessionId={dockSessionId}
              tmuxAvailable={tmux.available}
              directory={session?.directory ?? newConversation?.directory}
              remoteId={session?.remoteId ?? newConversation?.remoteId}
            />
          )}
        </div>
        {id && detailsVisible && (
          <PerfProfiler id="RightPanel">
          <RightPanel
            visible={detailsVisible}
            onCloseMobilePanel={closeMobilePanel}
            sessionId={id}
            platformId={session?.platform ?? newConversation?.platform}
            directory={session?.directory ?? newConversation?.directory}
            remoteId={session?.remoteId ?? newConversation?.remoteId}
            dirtyTick={changesDirtyTick}
            session={session ?? undefined}
            sessionTree={sessionTree}
            messageBookmarkGroups={messageBookmarkGroups}
            selectedMessageBookmarkKey={selectedMessageBookmarkKey}
            onRemoveMessageBookmark={handleRemoveMessageBookmark}
            onScrollToMessageBookmark={handleScrollToMessageBookmark}
            onNavigateCommit={showCommitSource}
            commitSourceStatus={commitSourceStatus}
          />
          </PerfProfiler>
        )}
        {session && (
          <>
            {visibleSessionWarnings.map((warning) => (
              <SessionWarningBanner
                key={sessionWarningKey(session.id, warning)}
                warning={warning}
                onDismiss={() => dismissSessionWarning(warning)}
              />
            ))}
            <McpAuthBanner sessionId={session.id} platformId={session.platform} />
          </>
        )}
        <SessionToasts
          agentNotice={view.agentNotice}
          dismissAgentNotice={view.dismissAgentNotice}
          {...toasts.state}
          {...toasts.setters}
          tmuxAvailable={tmux.available}
          liveConnectionHint={!!liveConnectionHint}
          hasDirectory={!!session?.directory}
          platformName={platformName}
          launching={launchingOpencode}
          onLaunch={handleLaunchOpencode}
        />
      </div>
    </Toast.Provider>
    </PerfProfiler>
  );
}
