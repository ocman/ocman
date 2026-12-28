// @vitest-environment jsdom
//
// #58: queueing is an explicit user gesture (Ctrl/Cmd+Enter), not an
// inference from the running state. handleSend(text, images, queue=true)
// must POST with queue=true and NOT create an optimistic thread bubble
// (pending.begin) — the compact queue list under the composer owns it.
// Without the flag the normal optimistic-bubble send runs, mid-turn
// included, so the running turn picks the prompt up instead of the user
// waiting for the whole turn to end.

import { describe, it, expect, beforeEach, vi } from 'vitest';
import { renderHook, act } from '@testing-library/react';
import { createRef } from 'react';
import type { MutableRefObject } from 'react';
import type { Session } from '../../lib/api';
import { useSessionActions, type UseSessionActionsOptions } from './useSessionActions';
import { BackendUnavailableError } from '../../lib/api';
import { MessageTooLargeError, SendRefusedError } from '../../lib/sendRefused';

const sendMessage = vi.fn().mockResolvedValue(undefined);

vi.mock('../../lib/apiStore', () => ({
  useApiStore: Object.assign(
    (selector: (s: Record<string, unknown>) => unknown) =>
      selector({
        sendMessage,
        abortSession: vi.fn().mockResolvedValue(undefined),
        archiveSession: vi.fn().mockResolvedValue(undefined),
      }),
    { getState: () => ({ pushClosedSession: vi.fn() }) },
  ),
}));

const { revertSession, unrevertSession } = vi.hoisted(() => ({
  revertSession: vi.fn().mockResolvedValue(undefined),
  unrevertSession: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('../../lib/api', () => ({
  api: { revertSession, unrevertSession },
  BackendUnavailableError: class BackendUnavailableError extends Error {},
}));
vi.mock('../../lib/remoteLog', () => ({ remoteLog: { error: vi.fn() } }));

const begin = vi.fn().mockReturnValue('entry-1');

function makeOptions(isRunningRef: MutableRefObject<boolean>): UseSessionActionsOptions {
  return {
    session: { id: 'sess-1', platform: 'opencode', directory: '/p', timeUpdated: 0 },
    portAvailable: true,
    caps: { revert: true, runtimeRestart: true } as UseSessionActionsOptions['caps'],
    pendingPermission: null,
    pendingQuestion: null,
    selectedModel: 'anthropic/x',
    selectedAgent: 'build',
    selectedReasoning: '',
    activeAgent: 'build',
    recentSessionsRef: createRef<Session[]>() as MutableRefObject<Session[]>,
    messagesRef: { current: [] },
    partsRef: { current: [] },
    isRunningRef,
    failedSends: [],
    setFailedSends: vi.fn(),
    pending: {
      pending: null,
      begin,
      fail: vi.fn(),
      clear: vi.fn(),
    } as unknown as UseSessionActionsOptions['pending'],
    navigate: vi.fn(),
    navigateToSession: vi.fn(),
    handleCompact: vi.fn().mockResolvedValue(undefined),
    handleNewSession: vi.fn().mockResolvedValue(undefined),
    handleTmuxShortcut: vi.fn(),
    openModal: vi.fn(),
    setShowRenameToast: vi.fn(),
    setShowDisconnectedToast: vi.fn(),
    setRestartToastMessage: vi.fn(),
    setCopyToastMessage: vi.fn(),
  };
}

beforeEach(() => {
  sendMessage.mockClear();
  begin.mockClear();
  revertSession.mockClear();
  unrevertSession.mockClear();
});

describe('useSessionActions — undo and redo (#293)', () => {
  it('shows the disconnected notice instead of calling OpenCode when it is not live', async () => {
    const options = makeOptions({ current: false });
    options.portAvailable = false;
    const { result } = renderHook(() => useSessionActions(options));

    await act(async () => { await result.current.handleCommand('redo', ''); });

    expect(unrevertSession).not.toHaveBeenCalled();
    expect(options.setShowDisconnectedToast).toHaveBeenCalledWith(true);
  });

  it('reverts the last message then reloads the thread', async () => {
    const options = makeOptions({ current: false });
    options.messagesRef.current = [
      { id: 'msg-1', data: { role: 'assistant' } },
      { id: 'ocman-failure-1', data: { role: 'notice' } },
    ] as typeof options.messagesRef.current;
    options.refreshThread = vi.fn().mockResolvedValue(undefined);
    const { result } = renderHook(() => useSessionActions(options));

    await act(async () => { await result.current.handleCommand('undo', ''); });

    expect(revertSession).toHaveBeenCalledWith('sess-1', 'msg-1');
    expect(options.refreshThread).toHaveBeenCalledOnce();
  });

  it('restores reverted messages then reloads the thread', async () => {
    const options = makeOptions({ current: false });
    options.refreshThread = vi.fn().mockResolvedValue(undefined);
    const { result } = renderHook(() => useSessionActions(options));

    await act(async () => { await result.current.handleCommand('redo', ''); });

    expect(unrevertSession).toHaveBeenCalledWith('sess-1');
    expect(options.refreshThread).toHaveBeenCalledOnce();
  });

  it('does not send a native undo when only closed history exists', async () => {
    const options = makeOptions({ current: false });
    options.messagesRef.current = [{ id: 'segment1_msg', data: { role: 'user' } }] as typeof options.messagesRef.current;
    options.refreshThread = vi.fn();
    const { result } = renderHook(() => useSessionActions(options));
    await act(async () => { await result.current.handleCommand('undo', ''); });
    expect(revertSession).not.toHaveBeenCalled();
    expect(options.refreshThread).not.toHaveBeenCalled();
  });
});

describe('useSessionActions — handleSend queue behaviour (#58)', () => {
  it('queue=true: POSTs with the queue flag and shows no optimistic bubble', async () => {
    const { result } = renderHook(() => useSessionActions(makeOptions({ current: true })));

    await act(async () => {
      await result.current.handleSend('follow up', undefined, true);
    });

    expect(begin).not.toHaveBeenCalled(); // no thread bubble; it's held
    // queue=true (last arg) tells the server to hold it for the next idle edge.
    expect(sendMessage).toHaveBeenCalledWith(
      'sess-1', 'follow up', undefined, 'anthropic/x', 'build', undefined, 'opencode', true, undefined, undefined,
    );
  });

  // Regression: a plain Enter send mid-turn used to be force-queued,
  // so it only reached the agent after the whole turn ended. It must go
  // out immediately (queue flag falsy) and get an optimistic bubble.
  it('mid-turn without the queue flag: sends now, optimistic bubble and all', async () => {
    const { result } = renderHook(() => useSessionActions(makeOptions({ current: true })));

    await act(async () => {
      await result.current.handleSend('interleave me');
    });

    expect(begin).toHaveBeenCalledTimes(1);
    // No queue flag — the server sends now.
    expect(sendMessage).toHaveBeenCalledWith(
      'sess-1', 'interleave me', undefined, 'anthropic/x', 'build', undefined, 'opencode', undefined, undefined, undefined,
    );
  });

  it('lets the composer retry backend outages instead of recording a failed send', async () => {
    sendMessage.mockRejectedValueOnce(new BackendUnavailableError());
    const options = makeOptions({ current: false });
    const { result } = renderHook(() => useSessionActions(options));

    await expect(act(async () => result.current.handleSend('keep trying'))).rejects.toBeInstanceOf(BackendUnavailableError);

    expect(options.pending.fail).not.toHaveBeenCalled();
    expect(options.setFailedSends).not.toHaveBeenCalled();
  });

  it.each([true, false])('says a message shares side questions, only when it names one (queue %s)', async (queue) => {
    const { result } = renderHook(() => useSessionActions(makeOptions({ current: true })));
    await act(async () => { await result.current.handleSend('use @btw-1', undefined, queue); });
    expect(sendMessage.mock.lastCall?.[8]).toBe(true);
    await act(async () => { await result.current.handleSend('btw, go on', undefined, queue); });
    expect(sendMessage.mock.lastCall?.[8]).toBeUndefined();
  });

  it('leaves a refused message to the composer, but keeps a refused retry', async () => {
    const refusal = new SendRefusedError('btw-1 has no answer');
    sendMessage.mockRejectedValueOnce(refusal).mockRejectedValueOnce(refusal);
    const options = makeOptions({ current: false });
    options.failedSends = [{ id: 'old', text: 'use @btw-1', shareAsides: true, error: 'x', failedAt: 1 }];
    const { result } = renderHook(() => useSessionActions(options));
    await expect(act(async () => result.current.handleSend('use @btw-1'))).rejects.toBe(refusal);
    expect(options.pending.clear).toHaveBeenCalled();
    expect(options.pending.fail).not.toHaveBeenCalled();
    expect(options.setFailedSends).not.toHaveBeenCalled();
    await act(async () => { result.current.handleRetrySend('old'); });
    expect(options.pending.fail).toHaveBeenCalledWith('btw-1 has no answer', expect.any(String));
  });

  it('marks a retry that is too large as final', async () => {
    sendMessage.mockRejectedValueOnce(new MessageTooLargeError());
    const options = makeOptions({ current: false });
    options.failedSends = [{ id: 'old', text: 'look', error: 'x', failedAt: 1 }];
    const { result } = renderHook(() => useSessionActions(options));
    await act(async () => { result.current.handleRetrySend('old'); });
    const update = vi.mocked(options.setFailedSends).mock.lastCall![0] as (list: typeof options.failedSends) => typeof options.failedSends;
    expect(update(options.failedSends)).toMatchObject([{ id: 'old', final: true }]);
  });

  it('retries a message the way it was first sent', async () => {
    const options = makeOptions({ current: false });
    options.failedSends = [true, undefined].map((shareAsides, id) => ({ id: String(id), text: 'use @btw-1', shareAsides, error: 'x', failedAt: 1 }));
    const { result } = renderHook(() => useSessionActions(options));
    for (const [id, want] of [['0', true], ['1', undefined]] as const) {
      await act(async () => { result.current.handleRetrySend(id); });
      expect(sendMessage.mock.lastCall?.[8]).toBe(want);
    }
  });

  it('refuses references in prompts a slash command sends, not in ones ocman runs itself', async () => {
    const options = makeOptions({ current: false });
    const { result } = renderHook(() => useSessionActions(options));
    await expect(act(async () => result.current.handleCommand('review', '@btw-1'))).rejects.toBeInstanceOf(SendRefusedError);
    expect(begin).not.toHaveBeenCalled();
    await act(async () => { await result.current.handleCommand('new', 'about @btw-1'); });
    expect(options.handleNewSession).toHaveBeenCalledWith('about @btw-1');
  });

  it('propagates queue failures so the composer keeps the message', async () => {
    const failure = new Error('failed to queue');
    sendMessage.mockRejectedValueOnce(failure);
    const { result } = renderHook(() => useSessionActions(makeOptions({ current: true })));

    await expect(act(async () => result.current.handleSend('keep queued', undefined, true))).rejects.toBe(failure);
  });

  it('leaves a busy rejection in the composer without a duplicate failed message', async () => {
    const failure = new Error('platforms: session is currently processing a prompt');
    sendMessage.mockRejectedValueOnce(failure);
    const options = makeOptions({ current: false });
    options.refreshThread = vi.fn().mockResolvedValue(undefined);
    options.reconcileThread = vi.fn().mockResolvedValue(undefined);
    const { result } = renderHook(() => useSessionActions(options));
    await expect(act(async () => result.current.handleSend('make pr when done'))).rejects.toBe(failure);
    expect(options.pending.clear).toHaveBeenCalledOnce();
    expect(options.refreshThread).not.toHaveBeenCalled();
    expect(options.reconcileThread).toHaveBeenCalledOnce();
    expect(options.setFailedSends).not.toHaveBeenCalled();
    expect(options.pending.fail).not.toHaveBeenCalled();
  });

  it('records and propagates immediate failures so the composer does not clear', async () => {
    const failure = new Error('send rejected');
    sendMessage.mockRejectedValueOnce(failure);
    const options = makeOptions({ current: false });
    const { result } = renderHook(() => useSessionActions(options));

    await expect(act(async () => result.current.handleSend('keep this'))).rejects.toBe(failure);
    expect(options.pending.fail).toHaveBeenCalledWith('send rejected', expect.any(String));
    expect(options.setFailedSends).toHaveBeenCalled();
  });
});
