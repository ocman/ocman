// @vitest-environment jsdom

import { act, renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { SessionMetadata } from '../../lib/sessionReducer';

const listWorktrees = vi.fn();
vi.mock('../../lib/randomId', () => ({ randomId: () => '11111111-1111-4111-8111-111111111111' }));
vi.mock('../../lib/api', () => ({
  api: { compactSession: vi.fn().mockResolvedValue(undefined), worktree: { list: (...args: unknown[]) => listWorktrees(...args) } },
}));
const createChildDraft = vi.hoisted(() => vi.fn());
vi.mock('../../lib/backendConversationDrafts', () => ({ createChildDraft }));
vi.mock('../../lib/remoteLog', () => ({ remoteLog: { error: vi.fn(), warn: vi.fn() } }));

import { api } from '../../lib/api';
import { useSessionCreation, type UseSessionCreationOptions } from './useSessionCreation';

const session = { id: 's1', directory: '/repo/a', platform: 'r-x:opencode', remoteId: 'r-x' } as SessionMetadata;

function opts(over: Partial<UseSessionCreationOptions> = {}): UseSessionCreationOptions {
  return {
    session,
    portAvailable: true,
    caps: { compact: true },
    selectedModel: '',
    activeModel: 'prov/model',
    selectedAgent: '',
    activeAgent: 'build',
    setSelectedAgent: vi.fn(),
    navigate: vi.fn(),
    ...over,
  };
}

describe('useSessionCreation', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    listWorktrees.mockRejectedValue(new Error('not a git repository'));
  });

  it('opens the new-conversation route, inheriting the platform only for the same project', () => {
    const o = opts();
    const { result } = renderHook(() => useSessionCreation(o));

    act(() => result.current.handleNewSessionInDirectory('/repo/.worktrees/a/feat'));
    expect(o.navigate).toHaveBeenLastCalledWith('/session/ocm_11111111-1111-4111-8111-111111111111?dir=%2Frepo%2F.worktrees%2Fa%2Ffeat&platform=r-x%3Aopencode&draftId=ocm_11111111-1111-4111-8111-111111111111');

    act(() => result.current.handleNewSessionInDirectory('/repo/other'));
    expect(o.navigate).toHaveBeenLastCalledWith('/session/ocm_11111111-1111-4111-8111-111111111111?dir=%2Frepo%2Fother&draftId=ocm_11111111-1111-4111-8111-111111111111');

    act(() => result.current.handleNewSessionInDirectory('/remote/repo', 'box', 'r-box:opencode'));
    expect(o.navigate).toHaveBeenLastCalledWith('/session/ocm_11111111-1111-4111-8111-111111111111?dir=%2Fremote%2Frepo&remoteId=box&platform=r-box%3Aopencode&draftId=ocm_11111111-1111-4111-8111-111111111111');
  });

  it('does not inherit a remote platform for an explicitly local checkout at the same path', async () => {
    const o = opts();
    const { result } = renderHook(() => useSessionCreation(o));
    await act(() => result.current.handleNewSessionInDirectory('/repo/a', 'local'));
    expect(o.navigate).toHaveBeenLastCalledWith('/session/ocm_11111111-1111-4111-8111-111111111111?dir=%2Frepo%2Fa&draftId=ocm_11111111-1111-4111-8111-111111111111');
  });

  it('starts a new conversation beside the open session, with an optional title', async () => {
    const o = opts();
    const { result } = renderHook(() => useSessionCreation(o));
    await act(() => result.current.handleNewSession('Fix login'));
    expect(o.navigate).toHaveBeenCalledWith('/session/ocm_11111111-1111-4111-8111-111111111111?dir=%2Frepo%2Fa&remoteId=r-x&platform=r-x%3Aopencode&title=Fix+login&draftId=ocm_11111111-1111-4111-8111-111111111111');

    const none = opts({ session: null });
    const { result: r2 } = renderHook(() => useSessionCreation(none));
    await act(() => r2.current.handleNewSession());
    expect(none.navigate).not.toHaveBeenCalled();
  });

  it('opens a draft linked to the open session, once per press', async () => {
    listWorktrees.mockResolvedValue({ worktrees: [{ main: true, path: '/repo/main' }] });
    createChildDraft.mockResolvedValue({ id: 'ocm_child' });
    const o = opts();
    const { result } = renderHook(() => useSessionCreation(o));
    await act(async () => { await Promise.all([result.current.handleNewChildSession(), result.current.handleNewChildSession()]); });
    expect(createChildDraft).toHaveBeenCalledExactlyOnceWith({ directory: '/repo/main', remoteId: 'r-x', platform: 'r-x:opencode', parentSessionId: 's1' });
    expect(o.navigate).toHaveBeenCalledExactlyOnceWith('/session/ocm_child?openDraft=1');

    const draft = opts({ session: null, newConversation: { directory: '/repo' } });
    const { result: r2 } = renderHook(() => useSessionCreation(draft));
    await act(() => r2.current.handleNewChildSession());
    expect(createChildDraft).toHaveBeenCalledOnce();
  });

  it('reports a failed child draft and allows another attempt', async () => {
    createChildDraft.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({ id: 'ocm_child' });
    const o = opts({ onError: vi.fn() });
    const { result } = renderHook(() => useSessionCreation(o));
    await act(() => result.current.handleNewChildSession());
    expect(o.onError).toHaveBeenCalledWith('Could not create child session: offline');
    expect(o.navigate).not.toHaveBeenCalled();
    await act(() => result.current.handleNewChildSession());
    expect(o.navigate).toHaveBeenCalledOnce();
  });

  it('opens a child of the current session while another parent is still pending', async () => {
    let finishFirst!: (draft: { id: string }) => void;
    createChildDraft.mockReturnValueOnce(new Promise((resolve) => { finishFirst = resolve; })).mockResolvedValueOnce({ id: 'ocm_second' });
    const o = opts();
    const { result, rerender } = renderHook((props: UseSessionCreationOptions) => useSessionCreation(props), { initialProps: o });
    let first!: Promise<void>;
    await act(async () => { first = result.current.handleNewChildSession(); });
    await vi.waitFor(() => expect(createChildDraft).toHaveBeenCalledOnce());
    rerender({ ...o, session: { ...session, id: 's2' } });
    await act(() => result.current.handleNewChildSession());
    expect(createChildDraft).toHaveBeenLastCalledWith(expect.objectContaining({ parentSessionId: 's2' }));
    await act(async () => { finishFirst({ id: 'ocm_first' }); await first; });
    expect(o.navigate).toHaveBeenCalledExactlyOnceWith('/session/ocm_second?openDraft=1');
  });

  it('ignores a late response after leaving the parent and coming back', async () => {
    let finishFirst!: (draft: { id: string }) => void;
    let failSecond!: (error: Error) => void;
    createChildDraft.mockReturnValueOnce(new Promise((resolve) => { finishFirst = resolve; }))
      .mockReturnValueOnce(new Promise((_, reject) => { failSecond = reject; }))
      .mockResolvedValueOnce({ id: 'ocm_third' });
    const o = opts({ onError: vi.fn() });
    const { result, rerender } = renderHook((props: UseSessionCreationOptions) => useSessionCreation(props), { initialProps: o });
    const leaveAndReturn = () => {
      rerender({ ...o, session: { ...session, id: 's2' } });
      rerender(o);
    };
    let first!: Promise<void>;
    let second!: Promise<void>;
    await act(async () => { first = result.current.handleNewChildSession(); });
    await vi.waitFor(() => expect(createChildDraft).toHaveBeenCalledTimes(1));
    leaveAndReturn();
    // The abandoned request must not block a new press on the same parent.
    await act(async () => { second = result.current.handleNewChildSession(); });
    await vi.waitFor(() => expect(createChildDraft).toHaveBeenCalledTimes(2));
    leaveAndReturn();
    await act(async () => { finishFirst({ id: 'ocm_first' }); failSecond(new Error('offline')); await Promise.all([first, second]); });
    expect(o.navigate).not.toHaveBeenCalled();
    expect(o.onError).not.toHaveBeenCalled();
    await act(() => result.current.handleNewChildSession());
    expect(o.navigate).toHaveBeenCalledExactlyOnceWith('/session/ocm_third?openDraft=1');
  });

  it('does not navigate when another session in the same checkout was opened meanwhile', async () => {
    let created!: (draft: { id: string }) => void;
    createChildDraft.mockReturnValueOnce(new Promise((resolve) => { created = resolve; }));
    const o = opts();
    const { result, rerender } = renderHook((props: UseSessionCreationOptions) => useSessionCreation(props), { initialProps: o });
    let pending!: Promise<void>;
    await act(async () => { pending = result.current.handleNewChildSession(); });
    await vi.waitFor(() => expect(createChildDraft).toHaveBeenCalled());
    rerender({ ...o, session: { ...session, id: 's2' } });
    await act(async () => { created({ id: 'ocm_child' }); await pending; });
    expect(o.navigate).not.toHaveBeenCalled();
  });

  it('compacts with the selected model and restores the agent', async () => {
    const o = opts({ selectedModel: 'anthropic/claude', selectedAgent: 'plan' });
    const { result } = renderHook(() => useSessionCreation(o));
    await act(() => result.current.handleCompact());
    expect(api.compactSession).toHaveBeenCalledWith('s1', 'anthropic', 'claude');
    expect(o.setSelectedAgent).toHaveBeenCalledWith('plan');

    const gated = opts({ caps: { compact: false } });
    const { result: r2 } = renderHook(() => useSessionCreation(gated));
    await act(() => r2.current.handleCompact());
    expect(api.compactSession).toHaveBeenCalledTimes(1);
  });

  it('propagates compaction failures to the command feedback', async () => {
    vi.mocked(api.compactSession).mockRejectedValueOnce(new Error('Session is busy'));
    const { result } = renderHook(() => useSessionCreation(opts()));
    await expect(result.current.handleCompact()).rejects.toThrow('Session is busy');
  });
});
