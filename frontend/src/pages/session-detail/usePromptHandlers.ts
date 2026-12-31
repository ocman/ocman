import { useCallback, useEffect, useState } from 'react';
import type { Dispatch, SetStateAction } from 'react';
import { api } from '../../lib/api';
import type { PlatformCapabilities } from '../../lib/api';
import type { PendingPermission } from '../../lib/sseHelpers';
import type { PendingQuestion } from '../../components/session/QuestionPrompt';
import { notifyPromptDismissed } from '../../lib/useToastNotify';
import { clearQuestionDraft } from '../../lib/questionDrafts';
import { remoteLog } from '../../lib/remoteLog';

/** Page-side callback fired after a prompt has been answered.
 *  Routes through the session reducer's `clearPrompt` action so the
 *  view-state mutation stays in one place. */
export type ClearPromptFn = (kind: 'permission' | 'question', id: string) => void;

/**
 * sessionStorage key prefix used to persist a pending question
 * across reloads. The state is per-session so two browser tabs
 * looking at different sessions don't clobber each other.
 */
const PENDING_QUESTION_KEY = 'ocman:pendingQuestion:';

/** Persist the active question so a refresh re-mounts it. */
export function storePendingQuestion(sessionId: string, question: PendingQuestion) {
  try {
    sessionStorage.setItem(PENDING_QUESTION_KEY + sessionId, JSON.stringify(question));
  } catch {
    /* quota exceeded or unavailable */
  }
}

/** Read a previously persisted question for the session, if any. */
export function loadPendingQuestion(sessionId: string): PendingQuestion | null {
  try {
    const raw = sessionStorage.getItem(PENDING_QUESTION_KEY + sessionId);
    if (!raw) return null;
    const parsed = JSON.parse(raw);
    if (parsed && parsed.requestId && Array.isArray(parsed.questions) && parsed.questions.length > 0) {
      return parsed as PendingQuestion;
    }
  } catch {
    /* corrupt or unavailable */
  }
  return null;
}

/**
 * Drop the persisted question for the session, and any unsubmitted
 * answers to `requestId`.
 *
 * `requestId` makes the clear id-safe, mirroring the reducer's
 * `clearPrompt`: a follow-up question asked between a dismissal being
 * decided and it being applied stays in memory, and must keep its
 * persisted copy too or a reload silently loses the prompt. Omit it
 * only when the intent really is "drop whatever is stored".
 */
export function clearPendingQuestion(sessionId: string, requestId?: string) {
  if (requestId) clearQuestionDraft(requestId);
  try {
    if (requestId && loadPendingQuestion(sessionId)?.requestId !== requestId) return;
    sessionStorage.removeItem(PENDING_QUESTION_KEY + sessionId);
  } catch {
    /* unavailable */
  }
}

export interface UsePromptHandlersOptions {
  session: { id: string } | null;
  portAvailable: boolean;
  caps: PlatformCapabilities;
  pendingPermission: PendingPermission | null;
  pendingQuestion: PendingQuestion | null;
  /** Clears the prompt in the reducer once the reply POST succeeds. */
  clearPrompt: ClearPromptFn;
}

export interface UsePromptHandlersResult {
  /** Authoritative permission minus any optimistically dismissed in-flight/settled reply. */
  visiblePermission: PendingPermission | null;
  /** Authoritative question minus any optimistically dismissed in-flight/settled reply. */
  visibleQuestion: PendingQuestion | null;
  /** True while a permission reply POST is in flight. */
  answeringPermission: boolean;
  /** Surfaced under the prompt when respondPermission rejects. */
  permissionError: string | null;
  setPermissionError: Dispatch<SetStateAction<string | null>>;
  /** True while a question reply / reject POST is in flight. */
  answeringQuestion: boolean;
  /** Surfaced under the prompt when respondQuestion rejects. */
  questionError: string | null;
  /** Submit a reply to the pending permission. Idempotent against
   *  rapid clicks (gated by `answeringPermission`). */
  handlePermissionReply: (reply: 'once' | 'always' | 'reject') => Promise<void>;
  /** Submit answers to the pending question. */
  handleQuestionReply: (answers: string[][]) => Promise<void>;
  /** Reject the pending question without answering. */
  handleQuestionReject: () => Promise<void>;
}

/**
 * Owns the response state for the per-session permission and
 * question prompts: in-flight flag, error message, and the three
 * handlers (allow / reply / reject) that POST to the platform API
 * and clear the prompt on success.
 *
 * The pending state itself stays in the page so the SSE handler
 * can also write to it; this hook only manages the post-back side.
 */
export function usePromptHandlers({
  session,
  portAvailable,
  caps,
  pendingPermission,
  pendingQuestion,
  clearPrompt,
}: UsePromptHandlersOptions): UsePromptHandlersResult {
  const { respondPermission, respondQuestion, rejectQuestion } = api;

  const [answeringPermission, setAnsweringPermission] = useState(false);
  const [permissionErrorState, setPermissionErrorState] = useState<{ id: string; message: string } | null>(null);
  const [answeringQuestion, setAnsweringQuestion] = useState(false);
  const [questionErrorState, setQuestionErrorState] = useState<{ id: string; message: string } | null>(null);
  // Optimistic dismissal overlays keyed by prompt ID. Keeping authoritative
  // reducer state intact until the POST settles preserves child-owned
  // permission retries, prevents usePromptSync from reopening an in-flight
  // question from lagging tool parts, and ensures a delayed failure for A
  // never overwrites a newer prompt B.
  const [dismissedPermissionId, setDismissedPermissionId] = useState<string | null>(null);
  const [dismissedQuestionId, setDismissedQuestionId] = useState<string | null>(null);

  const sessionId = session?.id;
  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- reset per-session optimistic overlay on route switch
    setDismissedPermissionId(null);
    setDismissedQuestionId(null);
    setPermissionErrorState(null);
    setQuestionErrorState(null);
  }, [sessionId]);

  const visiblePermission = pendingPermission && pendingPermission.permissionId !== dismissedPermissionId
    ? pendingPermission
    : null;
  const visibleQuestion = pendingQuestion && pendingQuestion.requestId !== dismissedQuestionId
    ? pendingQuestion
    : null;

  const permissionError = visiblePermission && permissionErrorState?.id === visiblePermission.permissionId
    ? permissionErrorState.message
    : null;
  const questionError = visibleQuestion && questionErrorState?.id === visibleQuestion.requestId
    ? questionErrorState.message
    : null;

  const setPermissionError: Dispatch<SetStateAction<string | null>> = useCallback((value) => {
    setPermissionErrorState((prev) => {
      const next = typeof value === 'function' ? value(prev?.message ?? null) : value;
      if (!next) return null;
      return { id: visiblePermission?.permissionId ?? prev?.id ?? '', message: next };
    });
  }, [visiblePermission?.permissionId]);

  const handlePermissionReply = useCallback(async (reply: 'once' | 'always' | 'reject') => {
    if (!visiblePermission || answeringPermission || !caps.respondPermission || !session) return;
    setPermissionErrorState(null);
    setAnsweringPermission(true);
    const repliedId = visiblePermission.permissionId;
    // OpenCode's permission API is session-scoped: route subagent
    // replies to the subagent's session.
    const targetSessionId = visiblePermission.sessionId || session.id;
    setDismissedPermissionId(repliedId);
    notifyPromptDismissed(targetSessionId);
    try {
      await respondPermission(targetSessionId, repliedId, reply);
      clearPrompt('permission', repliedId);
    } catch (e) {
      const msg = e instanceof Error ? e.message : 'Failed to respond to permission request';
      // The prompt outlived the actual permission request server-side
      // (OpenCode timed it out / restarted, or it was answered in
      // another client) and the SSE clearing event never arrived, so
      // it sat on screen as a stale prompt. OpenCode answers the reply
      // with PermissionNotFoundError. Treat that as "already resolved":
      // clear the dead prompt instead of showing the raw error.
      if (/PermissionNotFoundError|not found/i.test(msg)) {
        clearPrompt('permission', repliedId);
      } else {
        setDismissedPermissionId((prev) => (prev === repliedId ? null : prev));
        setPermissionErrorState({ id: repliedId, message: msg });
      }
    } finally {
      setAnsweringPermission(false);
    }
  }, [answeringPermission, caps.respondPermission, visiblePermission, respondPermission, session, clearPrompt]);

  const handleQuestionReply = useCallback(async (answers: string[][]) => {
    if (!visibleQuestion || answeringQuestion || !portAvailable || !caps.respondQuestion || !session) return;
    setQuestionErrorState(null);
    setAnsweringQuestion(true);
    const repliedId = visibleQuestion.requestId;
    setDismissedQuestionId(repliedId);
    notifyPromptDismissed(session.id);
    try {
      await respondQuestion(session.id, repliedId, answers);
      clearPrompt('question', repliedId);
      clearPendingQuestion(session.id, repliedId);
      setQuestionErrorState(null);
    } catch (e) {
      remoteLog.error('Failed to respond to question', e);
      setDismissedQuestionId((prev) => (prev === repliedId ? null : prev));
      setQuestionErrorState({
        id: repliedId,
        message: e instanceof Error ? e.message : 'Failed to submit answer',
      });
    } finally {
      setAnsweringQuestion(false);
    }
  }, [answeringQuestion, caps.respondQuestion, visibleQuestion, portAvailable, respondQuestion, session, clearPrompt]);

  const handleQuestionReject = useCallback(async () => {
    if (!visibleQuestion || answeringQuestion || !portAvailable || !caps.respondQuestion || !session) return;
    setAnsweringQuestion(true);
    const repliedId = visibleQuestion.requestId;
    setDismissedQuestionId(repliedId);
    notifyPromptDismissed(session.id);
    try {
      await rejectQuestion(session.id, repliedId);
      clearPrompt('question', repliedId);
      clearPendingQuestion(session.id, repliedId);
    } catch (e) {
      remoteLog.error('Failed to dismiss question', e);
      setDismissedQuestionId((prev) => (prev === repliedId ? null : prev));
    } finally {
      setAnsweringQuestion(false);
    }
  }, [answeringQuestion, caps.respondQuestion, visibleQuestion, portAvailable, rejectQuestion, session, clearPrompt]);

  return {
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
  };
}
