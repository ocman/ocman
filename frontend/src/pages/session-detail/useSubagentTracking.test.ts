// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import { useSubagentTracking } from './useSubagentTracking';
import { api, type Part } from '../../lib/api';
import { APIError } from '../../lib/api.requests';

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe('useSubagentTracking', () => {
  it('retries a syncing completed preview without changing the task IDs', async () => {
    vi.useFakeTimers();
    const data = { messages: [], parts: [], status: 'done' as const };
    const request = vi.spyOn(api, 'sessionTasks')
      .mockRejectedValueOnce(new APIError('syncing', 503, 'history-syncing'))
      .mockResolvedValue({ tasks: { ocm_child: data } });
    const parts = [{ id: 'tool', messageId: 'message', sessionId: 'parent', timeCreated: 1000,
      data: JSON.stringify({ type: 'tool', tool: 'task', state: { status: 'completed', metadata: { ocmanSessionId: 'ocm_child' } } }) }] satisfies Part[];
    const { result } = renderHook(() => useSubagentTracking(parts, 'parent'));
    await act(async () => vi.advanceTimersByTimeAsync(1_000));
    expect(request).toHaveBeenCalledTimes(2);
    expect(result.current.taskLiveOutput.ocm_child).toEqual(data);
  });

  it('continues tracking a busy child after the launch tool completes', async () => {
    vi.useFakeTimers();
    Object.defineProperty(document, 'hidden', { configurable: true, value: false });
    const request = vi.spyOn(api, 'sessionTasks').mockResolvedValue({
      tasks: { ocm_child: { messages: [], parts: [], status: 'busy' } },
    });
    const part = {
      id: 'tool', messageId: 'message', sessionId: 'parent', timeCreated: 1000,
      data: { type: 'tool', tool: 'task', state: { status: 'completed', metadata: { ocmanSessionId: 'ocm_child' } } },
    } as Part;
    const { result } = renderHook(() => useSubagentTracking([part], 'parent'));
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(result.current.runningTaskIds).toEqual([{ taskId: 'ocm_child', status: 'running' }]);
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    expect(request.mock.calls.length).toBeGreaterThan(1);
    request.mockResolvedValue({ tasks: { ocm_child: { messages: [], parts: [], status: 'waiting' } } });
    await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
    expect(result.current.runningTaskIds).toEqual([]);
    const settledCalls = request.mock.calls.length;
    await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
    expect(request).toHaveBeenCalledTimes(settledCalls);
  });

  it('does not treat retired new_session calls as native tasks', async () => {
    const request = vi.spyOn(api, 'sessionTasks').mockResolvedValue({ tasks: {} });
    const part = {
      id: 'tool-1', messageId: 'message-1', sessionId: 'parent-1', timeCreated: 1000,
      data: { type: 'tool', tool: 'new_session', state: { status: 'running' } },
    } as Part;

    renderHook(() => useSubagentTracking([part], 'parent-1'));
    await act(async () => { await Promise.resolve(); });
    expect(request).not.toHaveBeenCalled();
  });

  it('does not overlap slow running-task polls', async () => {
    vi.useFakeTimers();
    Object.defineProperty(document, 'hidden', { configurable: true, value: false });
    const request = vi.spyOn(api, 'sessionTasks').mockImplementation(() => new Promise(() => {}));
    const part = {
      id: 'tool-1',
      messageId: 'message-1',
      sessionId: 'parent-1',
      timeCreated: 1000,
      data: {
        type: 'tool',
        tool: 'task',
        state: { status: 'running', metadata: { ocmanSessionId: 'ocm_child' } },
      },
    } as Part;

    renderHook(() => useSubagentTracking([part], 'parent-1'));
    await act(async () => { await vi.advanceTimersByTimeAsync(6000); });
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('restarts polling when a running task is replaced', async () => {
    Object.defineProperty(document, 'hidden', { configurable: true, value: false });
    const request = vi.spyOn(api, 'sessionTasks').mockResolvedValue({ tasks: {} });
    const part = (taskId: string) => ({
      id: `tool-${taskId}`, messageId: 'message-1', sessionId: 'parent-1', timeCreated: 1000,
      data: { type: 'tool', tool: 'task', state: { status: 'running', metadata: { ocmanSessionId: taskId } } },
    }) as Part;
    const { rerender } = renderHook(
      ({ taskId }) => useSubagentTracking([part(taskId)], 'parent-1'),
      { initialProps: { taskId: 'ocm_first' } },
    );
    await act(async () => { await Promise.resolve(); });

    rerender({ taskId: 'ocm_second' });
    await act(async () => { await Promise.resolve(); });

    expect(request.mock.calls.at(-1)?.[1]).toEqual(['ocm_second']);
  });

  it('clears task state when the session changes', async () => {
    const { result, rerender } = renderHook(
      ({ sessionId }) => useSubagentTracking([], sessionId),
      { initialProps: { sessionId: 'first' } },
    );
    act(() => {
      result.current.setTaskLiveOutput({ task: { messages: [], parts: [] } });
    });

    rerender({ sessionId: 'second' });
    await act(async () => { await Promise.resolve(); });

    expect(result.current.taskLiveOutput).toEqual({});
  });
});
