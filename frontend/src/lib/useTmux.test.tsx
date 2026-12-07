// @vitest-environment jsdom
import { renderHook, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { queryClient } from './queryClient';

const store = vi.hoisted(() => ({
  getTmuxSessions: vi.fn(),
  getTmuxClients: vi.fn(),
  switchTmuxSession: vi.fn(),
  launchOpencodeInTmux: vi.fn(),
}));
vi.mock('./api', () => ({
  api: { tmuxSessions: store.getTmuxSessions, tmuxClients: store.getTmuxClients,
    tmuxSwitch: store.switchTmuxSession, tmuxLaunchOpencode: store.launchOpencodeInTmux },
}));

const { useTmux } = await import('./useTmux');

describe('useTmux', () => {
  beforeEach(() => {
    queryClient.clear();
    vi.clearAllMocks();
    store.getTmuxSessions.mockResolvedValue({ available: true, sessions: [{ name: 'work', resolvedPath: '/repo' }] });
    store.getTmuxClients.mockResolvedValue({ clients: [{ tty: '/dev/ttys001' }] });
  });

  it('loads sessions and clients and finds a session by directory', async () => {
    const { result } = renderHook(() => useTmux());
    await waitFor(() => expect(result.current.available).toBe(true));
    expect(result.current.isLocal).toBe(true);
    expect(result.current.clients).toEqual([{ tty: '/dev/ttys001' }]);
    expect(result.current.findSession('/repo')?.name).toBe('work');
    expect(result.current.findSession('/other')).toBeUndefined();
  });

  it('defaults missing lists to empty', async () => {
    store.getTmuxSessions.mockResolvedValue({ available: true });
    store.getTmuxClients.mockResolvedValue({});
    const { result } = renderHook(() => useTmux());
    await waitFor(() => expect(result.current.available).toBe(true));
    expect(result.current.sessions).toEqual([]);
    expect(result.current.clients).toEqual([]);
  });

  it('keeps sidebar data and actions stable on unrelated transcript renders', async () => {
    const { result, rerender } = renderHook(() => useTmux());
    await waitFor(() => expect(result.current.available).toBe(true));
    const snapshot = result.current;
    for (let i = 0; i < 50; i++) rerender();
    expect(result.current).toBe(snapshot);
  });
});
