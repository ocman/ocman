// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, renderHook, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from './api';
import { useCloseFactoryMol, useFactoryGraphTargets } from './factoryQueries';
import { useAddFactoryIssueComment, useDecideFactoryPlanGate, useFactoryIssues, useFactoryProposals, useResolveFactoryAuthorityGate, useCancelFactoryIssueTransfer, useSetFactoryCapacityPolicy, useTransferFactoryIssue, useWorkEpic } from './queries';

vi.mock('./api', () => ({ api: {
  factoryEpic: vi.fn(),
  factoryEpics: vi.fn(),
  factoryIssues: vi.fn(),
  factoryGraphTargets: vi.fn(),
  factoryCloseMol: vi.fn(),
  factoryIssueComments: vi.fn(),
  addFactoryIssueComment: vi.fn(),
  factoryQueue: vi.fn(),
  setFactoryCapacityPolicy: vi.fn(),
  factoryProposals: vi.fn(),
  factoryPlanGate: vi.fn(),
  resolveFactoryAuthorityGate: vi.fn(),
  transferFactoryIssue: vi.fn(),
  cancelFactoryIssueTransfer: vi.fn(),
} }));

function setup() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  return { client, wrapper };
}

describe('Factory query freshness', () => {
  beforeEach(() => vi.clearAllMocks());

  it('polls the live Epic detail, issues, and proposals', async () => {
    vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1' } as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([]);
    vi.mocked(api.factoryProposals).mockResolvedValue([]);
    const { client, wrapper } = setup();
    const hooks = [
      renderHook(() => useWorkEpic('epic-1'), { wrapper }),
      renderHook(() => useFactoryIssues('epic-1'), { wrapper }),
      renderHook(() => useFactoryProposals('epic-1'), { wrapper }),
    ];
    await waitFor(() => expect(hooks.every((hook) => hook.result.current.isSuccess)).toBe(true));
    for (const key of [['factory-epics', 'epic-1'], ['factory-epics', 'epic-1', 'issues'], ['factory-epics', 'epic-1', 'proposals']]) {
      const options = client.getQueryCache().find({ queryKey: key })?.options as { refetchInterval?: number } | undefined;
      expect(options?.refetchInterval).toBe(15_000);
    }
  });

  it('updates dependency targets after a Mol closes', async () => {
    const target = { id: 'mol', epicId: 'epic-1', project: '/repo', title: 'Root', kind: 'mol', status: 'open' };
    vi.mocked(api.factoryGraphTargets).mockResolvedValueOnce([target]).mockResolvedValueOnce([{ ...target, status: 'closed' }]);
    vi.mocked(api.factoryCloseMol).mockResolvedValue(undefined);
    const { wrapper } = setup();
    const { result } = renderHook(() => ({ catalog: useFactoryGraphTargets(), close: useCloseFactoryMol('epic-1') }), { wrapper });
    await waitFor(() => expect(result.current.catalog.data).toEqual([target]));
    await act(() => result.current.close.mutateAsync('mol'));
    await waitFor(() => expect(result.current.catalog.data?.[0].status).toBe('closed'));
  });

  it('refreshes Epics and the queue after mutations', async () => {
    vi.mocked(api.factoryPlanGate).mockResolvedValue({} as never);
    vi.mocked(api.resolveFactoryAuthorityGate).mockResolvedValue({} as never);
    vi.mocked(api.transferFactoryIssue).mockResolvedValue({ url: 'u' });
    vi.mocked(api.cancelFactoryIssueTransfer).mockResolvedValue(undefined);
    const { client, wrapper } = setup();
    const invalidate = vi.spyOn(client, 'invalidateQueries');
    const gate = renderHook(() => useDecideFactoryPlanGate('epic-1'), { wrapper });
    const authority = renderHook(() => useResolveFactoryAuthorityGate(), { wrapper });
    await act(() => gate.result.current.mutateAsync({ action: 'approve', expectedRevision: 1, expectedHash: 'hash' }));
    await act(() => authority.result.current.mutateAsync({ id: 'gate-1', action: 'approve' }));
    const transfer = renderHook(() => useTransferFactoryIssue(), { wrapper });
    await act(() => transfer.result.current.mutateAsync({ epicId: 'epic-1', issueId: 'issue-1' }));
    expect(api.transferFactoryIssue).toHaveBeenCalledWith('epic-1', 'issue-1');
    const cancel = renderHook(() => useCancelFactoryIssueTransfer(), { wrapper });
    await act(() => cancel.result.current.mutateAsync({ epicId: 'epic-1', issueId: 'issue-1' }));
    expect(api.cancelFactoryIssueTransfer).toHaveBeenCalledWith('epic-1', 'issue-1');
    expect(invalidate).toHaveBeenCalledTimes(16);
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['factory-epics'] });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['factory-queue'] });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['factory-control-action'] });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['inbox'] });
  });

  it('keeps comment and capacity caches current after extraction', async () => {
    const { client, wrapper } = setup();
    const comment = { id: 'comment', body: 'Review' } as never;
    vi.mocked(api.addFactoryIssueComment).mockResolvedValue(comment);
    const comments = renderHook(() => useAddFactoryIssueComment('epic', 'issue'), { wrapper });
    await act(() => comments.result.current.mutateAsync('Review'));
    await act(() => comments.result.current.mutateAsync('Review'));
    expect(client.getQueryData(['factory-issue-comments', 'epic', 'issue'])).toEqual([comment, comment]);
    const policy = { globalCapacity: 2, projectCapacity: 1, projectOverrides: {} };
    vi.mocked(api.setFactoryCapacityPolicy).mockResolvedValue(policy);
    const capacity = renderHook(() => useSetFactoryCapacityPolicy(), { wrapper });
    await act(() => capacity.result.current.mutateAsync(policy));
    expect(client.getQueryData(['factory-capacity-policy'])).toEqual(policy);
    comments.unmount();
    capacity.unmount();
    client.clear();
  });
});
