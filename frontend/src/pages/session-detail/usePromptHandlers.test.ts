// @vitest-environment jsdom
//
// Tests for usePromptHandlers' permission reply path, focused on the
// "stale prompt" case: a prompt that outlived its server-side
// permission request (OpenCode timed it out / restarted / it was
// answered elsewhere) and whose SSE clearing event never arrived. The
// reply POST then fails with PermissionNotFoundError and the prompt
// must be CLEARED, not left on screen with the raw error.

import { describe, it, expect, beforeEach, vi } from 'vitest';
import { renderHook, act } from '@testing-library/react';
import {
  usePromptHandlers,
  storePendingQuestion,
  loadPendingQuestion,
  clearPendingQuestion,
} from './usePromptHandlers';
import type { PlatformCapabilities } from '../../lib/api';
import { emptyQuestionDraft, loadQuestionDraft, saveQuestionDraft } from '../../lib/questionDrafts';
import type { PendingQuestion } from '../../components/session/QuestionPrompt';

const respondPermission = vi.fn();
const respondQuestion = vi.fn();
const rejectQuestion = vi.fn();

vi.mock('../../lib/api', () => ({
  api: {
    respondPermission: (...args: unknown[]) => respondPermission(...args),
    respondQuestion: (...args: unknown[]) => respondQuestion(...args),
    rejectQuestion: (...args: unknown[]) => rejectQuestion(...args),
  },
}));

vi.mock('../../lib/useToastNotify', () => ({ notifyPromptDismissed: vi.fn() }));
vi.mock('../../lib/remoteLog', () => ({ remoteLog: { error: vi.fn() } }));

const caps = { respondPermission: true, respondQuestion: true } as unknown as PlatformCapabilities;

const question: PendingQuestion = {
  requestId: 'q-1',
  questions: [{ question: 'pick one', header: 'h', options: [{ label: 'a' }] }],
} as unknown as PendingQuestion;

function makeHook(clearPrompt = vi.fn()) {
  return renderHook(() =>
    usePromptHandlers({
      session: { id: 'sess-1' },
      portAvailable: true,
      caps,
      pendingPermission: { permissionId: 'perm-1', permission: 'Run shell', patterns: [], sessionId: 'child-1', askedAt: 0 },
      pendingQuestion: null,
      clearPrompt,
    }),
  );
}

function makeQuestionHook(clearPrompt = vi.fn()) {
  return renderHook(() =>
    usePromptHandlers({
      session: { id: 'sess-1' },
      portAvailable: true,
      caps,
      pendingPermission: null,
      pendingQuestion: question,
      clearPrompt,
    }),
  );
}

describe('usePromptHandlers — permission reply', () => {
  beforeEach(() => {
    respondPermission.mockReset();
  });

  it('clears the stale prompt instead of showing the error on PermissionNotFoundError', async () => {
    respondPermission.mockRejectedValue(
      new Error('Permission request not found: perm-1\n{"_tag":"PermissionNotFoundError"}'),
    );
    const clearPrompt = vi.fn();
    const { result } = makeHook(clearPrompt);
    await act(async () => {
      await result.current.handlePermissionReply('once');
    });
    expect(clearPrompt).toHaveBeenCalledWith('permission', 'perm-1');
    expect(result.current.permissionError).toBeNull();
  });

  it('optimistically hides a child-owned permission and re-exposes it with error on failure without calling clearPrompt', async () => {
    let rejectPost!: (err: unknown) => void;
    respondPermission.mockReturnValueOnce(new Promise((_res, rej) => { rejectPost = rej; }));
    const clearPrompt = vi.fn();
    const { result } = makeHook(clearPrompt);
    expect(result.current.visiblePermission?.permissionId).toBe('perm-1');

    let replyPromise!: Promise<void>;
    await act(async () => {
      replyPromise = result.current.handlePermissionReply('once');
    });
    expect(result.current.visiblePermission).toBeNull();
    expect(clearPrompt).not.toHaveBeenCalled();

    await act(async () => {
      rejectPost('boom');
      await replyPromise;
    });
    expect(clearPrompt).not.toHaveBeenCalled();
    expect(result.current.visiblePermission?.permissionId).toBe('perm-1');
    expect(result.current.visiblePermission?.sessionId).toBe('child-1');
    expect(result.current.permissionError).toBe('Failed to respond to permission request');
  });

  it('no-ops when there is no pending permission', async () => {
    const clearPrompt = vi.fn();
    const { result } = renderHook(() =>
      usePromptHandlers({
        session: { id: 'sess-1' },
        portAvailable: true,
        caps,
        pendingPermission: null,
        pendingQuestion: null,
        clearPrompt,
      }),
    );
    await act(async () => {
      await result.current.handlePermissionReply('once');
    });
    expect(respondPermission).not.toHaveBeenCalled();
    expect(clearPrompt).not.toHaveBeenCalled();
  });
});

describe('usePromptHandlers — question reply', () => {
  beforeEach(() => {
    respondQuestion.mockReset();
    rejectQuestion.mockReset();
  });

  it('clears the prompt and persisted state on success', async () => {
    respondQuestion.mockResolvedValue(undefined);
    const clearPrompt = vi.fn();
    const { result } = makeQuestionHook(clearPrompt);
    await act(async () => {
      await result.current.handleQuestionReply([['a']]);
    });
    expect(respondQuestion).toHaveBeenCalledWith('sess-1', 'q-1', [['a']]);
    expect(clearPrompt).toHaveBeenCalledWith('question', 'q-1');
    expect(result.current.questionError).toBeNull();
  });

  it('surfaces the error and restores visibility when respondQuestion rejects, without clobbering a newer question B', async () => {
    let rejectA!: (err: Error) => void;
    respondQuestion.mockReturnValueOnce(new Promise((_res, rej) => { rejectA = rej; }));
    const clearPrompt = vi.fn();
    const questionB: PendingQuestion = { ...question, requestId: 'q-2' };
    const { result, rerender } = renderHook(
      ({ pendingQuestion }) => usePromptHandlers({
        session: { id: 'sess-1' },
        portAvailable: true,
        caps,
        pendingPermission: null,
        pendingQuestion,
        clearPrompt,
      }),
      { initialProps: { pendingQuestion: question as PendingQuestion | null } },
    );

    let replyPromise!: Promise<void>;
    await act(async () => {
      replyPromise = result.current.handleQuestionReply([['a']]);
    });
    // Optimistically hidden while POST is in flight; reducer untouched.
    expect(result.current.visibleQuestion).toBeNull();
    expect(clearPrompt).not.toHaveBeenCalled();

    // Newer question B arrives before A's POST rejects.
    rerender({ pendingQuestion: questionB });
    expect(result.current.visibleQuestion?.requestId).toBe('q-2');

    await act(async () => {
      rejectA(new Error('nope'));
      await replyPromise;
    });
    // Delayed rejection of A does not clobber B or show A's error on B.
    expect(result.current.visibleQuestion?.requestId).toBe('q-2');
    expect(result.current.questionError).toBeNull();
  });

  it('keeps an answered question hidden even if authoritative state still holds the same id before SSE catches up', async () => {
    respondQuestion.mockResolvedValueOnce(undefined);
    const clearPrompt = vi.fn();
    const { result } = makeQuestionHook(clearPrompt);
    await act(async () => {
      await result.current.handleQuestionReply([['a']]);
    });
    expect(clearPrompt).toHaveBeenCalledWith('question', 'q-1');
    // Even though the test harness kept pendingQuestion = q-1, visibleQuestion stays null.
    expect(result.current.visibleQuestion).toBeNull();
  });

  it('falls back to a generic message for a non-Error rejection', async () => {
    respondQuestion.mockRejectedValue('weird');
    const { result } = makeQuestionHook();
    await act(async () => {
      await result.current.handleQuestionReply([['a']]);
    });
    expect(result.current.questionError).toBe('Failed to submit answer');
  });

  it('no-ops when there is no pending question', async () => {
    const { result } = makeHook(); // pendingQuestion is null here
    await act(async () => {
      await result.current.handleQuestionReply([['a']]);
    });
    expect(respondQuestion).not.toHaveBeenCalled();
  });
});

describe('usePromptHandlers — question reject', () => {
  beforeEach(() => {
    rejectQuestion.mockReset();
  });

  it('clears the prompt on success', async () => {
    rejectQuestion.mockResolvedValue(undefined);
    const clearPrompt = vi.fn();
    const { result } = makeQuestionHook(clearPrompt);
    await act(async () => {
      await result.current.handleQuestionReject();
    });
    expect(rejectQuestion).toHaveBeenCalledWith('sess-1', 'q-1');
    expect(clearPrompt).toHaveBeenCalledWith('question', 'q-1');
  });

  it('optimistically hides and restores visibility when rejectQuestion rejects', async () => {
    rejectQuestion.mockRejectedValue(new Error('fail'));
    const clearPrompt = vi.fn();
    const { result } = makeQuestionHook(clearPrompt);
    await act(async () => {
      await result.current.handleQuestionReject();
    });
    expect(clearPrompt).not.toHaveBeenCalled();
    expect(result.current.visibleQuestion?.requestId).toBe('q-1');
  });

  it('no-ops when there is no pending question', async () => {
    const { result } = makeHook();
    await act(async () => {
      await result.current.handleQuestionReject();
    });
    expect(rejectQuestion).not.toHaveBeenCalled();
  });
});

describe('pending-question persistence helpers', () => {
  beforeEach(() => {
    sessionStorage.clear();
  });

  it('stores, loads, and clears a pending question round-trip', () => {
    storePendingQuestion('sess-1', question);
    expect(loadPendingQuestion('sess-1')).toEqual(question);
    clearPendingQuestion('sess-1');
    expect(loadPendingQuestion('sess-1')).toBeNull();
  });

  // The poll that dismisses an externally-answered question is id-safe
  // in memory (clearPrompt no-ops on a mismatched id). The persisted
  // copy has to be too: a follow-up asked between the poll being issued
  // and its response landing survives in memory but would lose its
  // storage entry, so a reload would drop the prompt.
  it('keeps a follow-up question that arrived after the cleared one', () => {
    const followUp = { ...question, requestId: 'q-2' };
    storePendingQuestion('sess-1', followUp);
    clearPendingQuestion('sess-1', 'q-1');
    expect(loadPendingQuestion('sess-1')).toEqual(followUp);
  });

  it('drops the unsubmitted answers of the cleared question only', () => {
    const draft = { ...emptyQuestionDraft(), customTexts: { 0: 'typed' } };
    saveQuestionDraft('q-1', question.questions, draft);
    saveQuestionDraft('q-2', question.questions, draft);
    clearPendingQuestion('sess-1', 'q-1');
    expect(loadQuestionDraft('q-1', question.questions)).toEqual(emptyQuestionDraft());
    expect(loadQuestionDraft('q-2', question.questions)).toEqual(draft);
  });

  it('returns null for a corrupt/invalid stored value', () => {
    sessionStorage.setItem('ocman:pendingQuestion:sess-1', '{not json');
    expect(loadPendingQuestion('sess-1')).toBeNull();
    sessionStorage.setItem('ocman:pendingQuestion:sess-1', JSON.stringify({ requestId: 'x', questions: [] }));
    expect(loadPendingQuestion('sess-1')).toBeNull();
  });
});
