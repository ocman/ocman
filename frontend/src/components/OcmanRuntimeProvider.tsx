import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AssistantRuntimeProvider,
  useExternalStoreRuntime,
  type AppendMessage,
  type ThreadMessageLike,
} from '@assistant-ui/react';
import type { AgentInfo, Message, Part, SessionModelEntry, SessionStatus, TaskSessionData } from '../lib/api';
import { useApiStore } from '../lib/apiStore';
import { useConversationViewSetting } from '../lib/conversationView';
import { AgentsContext } from '../lib/agentColor';
import { FailedSendsContext, type FailedSendsContextValue } from '../lib/failedSendsContext';
import type { FailedSend } from '../lib/failedSends';
import { computeIsRunning, createConvertMessages, parsePart } from '../lib/convertMessages';
import { createComputeTurnStats, ModelLabelsContext } from '../lib/turnStats';
import { formatModelRef, isSessionRunning } from '../lib/sessionStatus';
import { TurnSpeechContext, useTurnSpeech } from '../lib/turnSpeech';
import { convertThreadMessage } from '../lib/threadMessageAdapter';
import { ReadingWindowContext } from './assistant/readingWindowContext';
import type { PendingSend } from '../pages/session-detail/usePendingSend';
import { A2UIActionContext } from '../lib/a2uiActionContext';
import type { A2UIAction } from '../lib/a2ui';

interface Props {
  messages: Message[];
  parts: Part[];
  sessionId: string;
  platformId?: string;
  sessionStatus?: SessionStatus;
  speechConnected?: boolean;
  speechReconciled?: boolean;
  /**
   * Whether the composer may currently send messages. Typically this
   * is `platformCapabilities.composer && portAvailable` — that is, the
   * owning platform supports composition AND the live connection is up.
   * When false, `onNew` is a no-op.
   */
  canSend: boolean;
  // Agent that the user is about to send the next message as. Used to color
  // user messages that haven't been replied to yet.
  pendingAgent?: string;
  // Agent metadata (including colors) loaded from the OpenCode /agent API.
  agents?: AgentInfo[];
  // Model palette metadata used to render friendly model names in turns.
  modelEntries?: SessionModelEntry[];
  // Sub-session data from task sessions for embedded thread rendering.
  taskLiveOutput?: Record<string, TaskSessionData>;
  // Absolute path of the session's working directory. Used to display
  // file paths in muted read lines as project-relative instead of just
  // basenames, so the reader can locate the file in their checkout.
  projectDirectory?: string;
  /** Sends that failed on the client and are awaiting Retry / Dismiss. */
  failedSends?: FailedSend[];
  pendingSend?: PendingSend | null;
  onRetryFailedSend?: (id: string) => void;
  onDismissFailedSend?: (id: string) => void;
  children: React.ReactNode;
}

export function OcmanRuntimeProvider({
  messages,
  parts,
  sessionId,
  platformId,
  sessionStatus,
  speechConnected = false,
  speechReconciled = true,
  canSend,
  pendingAgent,
  agents,
  modelEntries,
  taskLiveOutput,
  projectDirectory,
  failedSends,
  pendingSend,
  onRetryFailedSend,
  onDismissFailedSend,
  children,
}: Props) {
  const agentList = useMemo(() => agents ?? [], [agents]);
  const modelLabels = useMemo(() => {
    const out: Record<string, string> = {};
    for (const entry of modelEntries ?? []) {
      const raw = formatModelRef(entry.provider, entry.model);
      if (raw && entry.modelName) out[raw] = entry.modelName;
    }
    return out;
  }, [modelEntries]);
  const sendMessage = useApiStore((state) => state.sendMessage);
  // Display-only reasoning visibility (the `/thinking` toggle, #290).
  const showReasoning = useConversationViewSetting('showReasoning');
  const hasActiveReasoning = useMemo(() => showReasoning && parts.some((part) => {
    const data = parsePart(part);
    return data.type === 'reasoning' && data.time?.start !== undefined && data.time.end === undefined;
  }), [parts, showReasoning]);
  const [reasoningNow, setReasoningNow] = useState(Date.now);
  useEffect(() => {
    if (!hasActiveReasoning) return;
    // eslint-disable-next-line react-hooks/set-state-in-effect -- syncs with the wall clock when the timer starts; Date.now() is impure in render
    setReasoningNow(Date.now());
    const timer = window.setInterval(() => setReasoningNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [hasActiveReasoning]);

  // Index failed sends by their optimistic message id so convertMessages can
  // attach the failure metadata (and the AssistantThread renderer can pull
  // the entry directly from context).
  const failedById = useMemo(() => {
    const out: Record<string, FailedSend> = {};
    for (const e of failedSends ?? []) out[e.id] = e;
    return out;
  }, [failedSends]);

  const failedCtx = useMemo<FailedSendsContextValue>(() => ({
    byId: failedById,
    retry: onRetryFailedSend ?? (() => {}),
    dismiss: onDismissFailedSend ?? (() => {}),
  }), [failedById, onRetryFailedSend, onDismissFailedSend]);

  // Per-instance converter: each session-detail page mounts its own
  // OcmanRuntimeProvider, so the result-array cache and the
  // `partsByMsg` memo live for the lifetime of THIS session's
  // provider — never cross-contaminating across sessions. The
  // closure is rebuilt on `sessionId` change so a stale cache can't
  // survive a navigation between sessions sharing the same page
  // mount. `sessionId` is in the dep list deliberately even though
  // `createConvertMessages()` doesn't read it — the dep is the
  // *trigger* that drops the previous closure.
  // eslint-disable-next-line react-hooks/exhaustive-deps -- explicit owner/session cache boundary
  const convert = useMemo(() => createConvertMessages(), [sessionId, platformId]);

  const isRunning = useMemo(() => sessionStatus === undefined
    ? computeIsRunning(messages)
    : isSessionRunning(messages.at(-1) ?? null, sessionStatus), [messages, sessionStatus]);

  // eslint-disable-next-line react-hooks/exhaustive-deps -- explicit owner/session cache boundary
  const computeStats = useMemo(() => createComputeTurnStats(), [sessionId, platformId]);
  const turnStatsMap = useMemo(
    () => computeStats(messages, parts, isRunning),
    [computeStats, messages, parts, isRunning],
  );

  const converted = useMemo(() => {
    const serverMessages = convert(messages, parts, pendingAgent, taskLiveOutput, projectDirectory, failedById, showReasoning, reasoningNow, turnStatsMap);
    const serverIds = new Set(serverMessages.map((message) => message.id));
    const missingFailures = (failedSends ?? []).filter((entry) => !serverIds.has(entry.id) && entry.id !== pendingSend?.id);
    if (missingFailures.length === 0 && !pendingSend) return serverMessages;
    const optimistic: ThreadMessageLike[] = pendingSend ? [{
      id: pendingSend.id,
      role: 'user',
      content: [
        { type: 'text', text: pendingSend.text },
        ...(pendingSend.images ?? []).map((image) => ({ type: 'image' as const, image: image.url })),
      ],
      createdAt: new Date(pendingSend.startedAt),
      metadata: { custom: { agent: pendingSend.agent, activityPending: !pendingSend.error, ...(pendingSend.error ? { failed: { error: pendingSend.error } } : {}) } },
    }] : [];
    return [...serverMessages, ...missingFailures.map((entry): ThreadMessageLike => ({
      id: entry.id,
      role: 'user',
      content: entry.text,
      createdAt: new Date(entry.failedAt),
      metadata: { custom: { failed: { error: entry.error, imagesDropped: !!entry.imagesDropped } } },
    })), ...optimistic];
  }, [convert, messages, parts, pendingAgent, taskLiveOutput, projectDirectory, failedById, failedSends, pendingSend, showReasoning, reasoningNow, turnStatsMap]);
  const speech = useTurnSpeech(messages, parts, turnStatsMap,
    `${platformId ?? ''}:${sessionId}`, sessionStatus, speechConnected, speechReconciled);

  // Stable onNew callback — only changes when canSend, sessionId, or
  // sendMessage change. This prevents the store adapter object from
  // getting a new `onNew` reference on every render.
  const onNew = useCallback(async (message: AppendMessage) => {
    if (!canSend) return;
    const textPart = message.content.find((c) => c.type === 'text');
    const text = textPart && textPart.type === 'text' ? textPart.text : '';
    const imageParts = message.content
      .filter((c): c is { type: 'image'; image: string } => c.type === 'image' && 'image' in c)
      .map((c) => ({ url: c.image, mime: 'image/png' }));
    if (!text && imageParts.length === 0) return;
    await sendMessage(sessionId, text, imageParts.length > 0 ? imageParts : undefined, undefined, undefined, undefined, platformId);
  }, [canSend, sendMessage, sessionId, platformId]);

  // Memoize the store adapter so useExternalStoreRuntime's
  // unconditional useEffect (`runtime.setAdapter(store)`) receives
  // the same object reference when nothing changed. Without this,
  // every render creates a new adapter object → setAdapter fires →
  // store subscribers re-render → infinite loop.
  const store = useMemo(() => ({
    messages: converted,
    isRunning,
    convertMessage: convertThreadMessage,
    onNew,
  }), [converted, isRunning, onNew]);

  const runtime = useExternalStoreRuntime(store);
  const readingWindow = useMemo(() => ({ source: messages, converted }), [messages, converted]);
  const sendUIAction = useCallback(async (action: A2UIAction) => {
    if (!canSend || !platformId) throw new Error('The owning session is disconnected or read-only.');
    await sendMessage(sessionId, `A2UI user response:\n${JSON.stringify(action)}`, undefined, undefined, undefined, undefined, platformId);
  }, [canSend, platformId, sendMessage, sessionId]);
  const uiActions = useMemo(() => ({ scope: `${platformId}:${sessionId}`, send: canSend && platformId ? sendUIAction : undefined }), [platformId, sessionId, canSend, sendUIAction]);

  return (
    <AgentsContext.Provider value={agentList}>
        <FailedSendsContext.Provider value={failedCtx}>
        <ModelLabelsContext.Provider value={modelLabels}>
            <AssistantRuntimeProvider runtime={runtime}>
              <TurnSpeechContext.Provider value={speech}>
                <A2UIActionContext.Provider value={uiActions}>
                  <ReadingWindowContext.Provider value={readingWindow}>{children}</ReadingWindowContext.Provider>
                </A2UIActionContext.Provider>
              </TurnSpeechContext.Provider>
            </AssistantRuntimeProvider>
        </ModelLabelsContext.Provider>
      </FailedSendsContext.Provider>
    </AgentsContext.Provider>
  );
}
