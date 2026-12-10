import { useCallback, useState } from 'react';
import type { Dispatch, SetStateAction } from 'react';
import { api } from '../../lib/api';
import type { PlatformCapabilities } from '../../lib/api';
import type { PendingPermission } from '../../lib/sseHelpers';
import type { PendingQuestion } from '../../components/session/QuestionPrompt';
import { notifyPromptDismissed } from '../../lib/useToastNotify';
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
 * Drop the persisted question for the session.
 *
 * `requestId` makes the clear id-safe, mirroring the reducer's
 * `clearPrompt`: a follow-up question asked between a dismissal being
 * decided and it being applied stays in memory, and must keep its
 * persisted copy too or a reload silently loses the prompt. Omit it
 * only when the intent really is "drop whatever is stored".
 */
export function clearPendingQuestion(sessionId: string, requestId?: string) {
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
  /** Clears the prompt in the reducer immediately (optimistically). */
  clearPrompt: ClearPromptFn;
  /** Restores the permission prompt if the reply POST fails. */
  restorePermission?: (permission: PendingPermission) => void;
  /** Restores the question prompt if the reply/reject POST fails. */
  restoreQuestion?: (question: PendingQuestion) => void;
}

export interface UsePromptHandlersResult {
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
  restorePermission,
  restoreQuestion,
}: UsePromptHandlersOptions): UsePromptHandlersResult {
  const { respondPermission, respondQuestion, rejectQuestion } = api;

  const [answeringPermission, setAnsweringPermission] = useState(false);
  const [permissionError, setPermissionError] = useState<string | null>(null);
  const [answeringQuestion, setAnsweringQuestion] = useState(false);
  const [questionError, setQuestionError] = useState<string | null>(null);

  const handlePermissionReply = useCallback(async (reply: 'once' | 'always' | 'reject') => {
    if (!pendingPermission || answeringPermission || !caps.respondPermission || !session) return;
    setPermissionError(null);
    setAnsweringPermission(true);
    const snapshot = pendingPermission;
    const repliedId = snapshot.permissionId;
    // OpenCode's permission API is session-scoped: route subagent
    // replies to the subagent's session.
    const targetSessionId = snapshot.sessionId || session.id;
    // Optimistically dismiss the prompt so the UI responds immediately.
    // The reducer's clearPrompt action no-ops if a follow-up prompt arrived.
    clearPrompt('permission', repliedId);
    notifyPromptDismissed(targetSessionId);
    try {
      await respondPermission(targetSessionId, repliedId, reply);
    } catch (e) {
      const msg = e instanceof Error ? e.message : 'Failed to respond to permission request';
      // The prompt outlived the actual permission request server-side
      // (OpenCode timed it out / restarted, or it was answered in
      // another client) and the SSE clearing event never arrived, so
      // it sat on screen as a stale prompt. OpenCode answers the reply
      // with PermissionNotFoundError. Treat that as "already resolved":
      // keep the dead prompt cleared instead of restoring it with an error.
      if (!/PermissionNotFoundError|not found/i.test(msg)) {
        restorePermission?.(snapshot);
        setPermissionError(msg);
      }
    } finally {
      setAnsweringPermission(false);
    }
  }, [answeringPermission, caps.respondPermission, pendingPermission, respondPermission, session, clearPrompt, restorePermission]);

  const handleQuestionReply = useCallback(async (answers: string[][]) => {
    if (!pendingQuestion || answeringQuestion || !portAvailable || !caps.respondQuestion || !session) return;
    setQuestionError(null);
    setAnsweringQuestion(true);
    const snapshot = pendingQuestion;
    const repliedId = snapshot.requestId;
    clearPrompt('question', repliedId);
    clearPendingQuestion(session.id, repliedId);
    notifyPromptDismissed(session.id);
    try {
      await respondQuestion(session.id, repliedId, answers);
      setQuestionError(null);
    } catch (e) {
      remoteLog.error('Failed to respond to question', e);
      restoreQuestion?.(snapshot);
      storePendingQuestion(session.id, snapshot);
      setQuestionError(e instanceof Error ? e.message : 'Failed to submit answer');
    } finally {
      setAnsweringQuestion(false);
    }
  }, [answeringQuestion, caps.respondQuestion, pendingQuestion, portAvailable, respondQuestion, session, clearPrompt, restoreQuestion]);

  const handleQuestionReject = useCallback(async () => {
    if (!pendingQuestion || answeringQuestion || !portAvailable || !caps.respondQuestion || !session) return;
    setAnsweringQuestion(true);
    const snapshot = pendingQuestion;
    const repliedId = snapshot.requestId;
    clearPrompt('question', repliedId);
    clearPendingQuestion(session.id, repliedId);
    notifyPromptDismissed(session.id);
    try {
      await rejectQuestion(session.id, repliedId);
    } catch (e) {
      remoteLog.error('Failed to dismiss question', e);
      restoreQuestion?.(snapshot);
      storePendingQuestion(session.id, snapshot);
    } finally {
      setAnsweringQuestion(false);
    }
  }, [answeringQuestion, caps.respondQuestion, pendingQuestion, portAvailable, rejectQuestion, session, clearPrompt, restoreQuestion]);

  return {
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
