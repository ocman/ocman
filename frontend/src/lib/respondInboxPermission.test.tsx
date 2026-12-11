// @vitest-environment jsdom
import type { ReactNode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { InboxResponse } from './api';
import {
  inboxPermissionKey,
  resetInboxOptimistic,
  useInboxOptimisticState,
  useInboxPermissionState,
} from './inboxOptimistic';
import { useInbox, useRespondInboxPermission } from './queries';

const respondPermission = vi.fn();
const fetchInbox = vi.fn();

vi.mock('./api', () => ({
  api: {
    inbox: (...args: unknown[]) => fetchInbox(...args),
    respondPermission: (...args: unknown[]) => respondPermission(...args),
  },
}));

vi.mock('./useGlobalEvents', () => ({
  onInboxChanged: () => () => {},
  onSseConnect: () => () => {},
}));

const sampleInbox: InboxResponse = {
  items: [
    {
      id: 'i1',
      remoteId: 'local',
      category: 'permission',
      title: 'Allow bash',
      body: 'ls',
      createdAt: 100,
      permission: {
        permissionId: 'perm-1',
        sessionId: 'sess-1',
        platform: 'opencode',
        permission: 'bash',
        patterns: ['ls'],
      },
    },
    {
      id: 'i2',
      remoteId: 'local',
      category: 'general',
      title: 'Other',
      body: 'details',
      createdAt: 90,
      pinned: false,
    },
  ],
  unreadTotal: 2,
};

describe('useRespondInboxPermission', () => {
  beforeEach(() => {
    respondPermission.mockReset();
    fetchInbox.mockReset();
    fetchInbox.mockResolvedValue({ items: [], unreadTotal: 0 });
    resetInboxOptimistic();
  });

  it('optimistically hides only the replied permission, preserves concurrent pins on rollback, and keeps failure error visible', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    client.setQueryData(['inbox'], sampleInbox);

    let rejectPost!: (err: Error) => void;
    respondPermission.mockReturnValueOnce(new Promise((_res, rej) => { rejectPost = rej; }));

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(() => ({
      inbox: useInbox(),
      respond: useRespondInboxPermission(),
      permState: useInboxPermissionState(sampleInbox.items[0].permission!),
    }), { wrapper });

    let promise!: Promise<unknown>;
    await act(async () => {
      promise = result.current.respond.mutateAsync({
        permission: sampleInbox.items[0].permission!,
        reply: 'once',
      }).catch(() => {});
    });

    // Item A is hidden immediately in the view without mutating the authoritative cache.
    expect(result.current.inbox.data?.items.map((i) => i.id)).toEqual(['i2']);

    // Concurrent pin on item B lands while reply A is still in flight.
    act(() => {
      client.setQueryData<InboxResponse>(['inbox'], (data) => data && {
        ...data,
        items: data.items.map((item) => (item.id === 'i2' ? { ...item, pinned: true, pinnedAt: 500 } : item)),
      });
    });

    await act(async () => {
      rejectPost(new Error('network error'));
      await promise;
    });

    // Item A reappears with its persisted error message AND item B stays pinned.
    expect(result.current.inbox.data?.items.map((i) => i.id)).toEqual(['i1', 'i2']);
    expect(result.current.inbox.data?.items.find((i) => i.id === 'i2')?.pinned).toBe(true);
    expect(result.current.permState.error).toBe('Could not send your response. Please try again.');
    expect(result.current.permState.acknowledged).toBe(false);
  });

  it.each([
    {
      name: 'omits the resolved row',
      fresh: { items: [sampleInbox.items[1]], unreadTotal: 1 },
      wantIds: ['i2'],
      wantAcknowledged: false,
    },
    {
      name: 'still contains the row after a failed backend archive',
      fresh: sampleInbox,
      wantIds: ['i1', 'i2'],
      wantAcknowledged: true,
    },
  ])('retires dismissal and tracks acknowledged state after a fresh post-settlement read that $name', async ({ fresh, wantIds, wantAcknowledged }) => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    client.setQueryData(['inbox'], sampleInbox);
    respondPermission.mockResolvedValueOnce(undefined);
    fetchInbox.mockResolvedValueOnce(fresh);

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(() => ({
      inbox: useInbox(),
      respond: useRespondInboxPermission(),
      optimistic: useInboxOptimisticState(),
      permState: useInboxPermissionState(sampleInbox.items[0].permission!),
    }), { wrapper });

    await act(async () => {
      await result.current.respond.mutateAsync({
        permission: sampleInbox.items[0].permission!,
        reply: 'once',
      });
    });

    await waitFor(() => expect(result.current.optimistic.dismissed.size).toBe(0));
    expect(result.current.inbox.data?.items.map((i) => i.id)).toEqual(wantIds);
    expect(result.current.permState.acknowledged).toBe(wantAcknowledged);
  });

  it('keeps an acknowledged permission hidden while post-settlement inbox refresh fails', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    client.setQueryData(['inbox'], sampleInbox);
    respondPermission.mockResolvedValueOnce(undefined);
    fetchInbox.mockRejectedValueOnce(new Error('offline'));

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(() => ({
      inbox: useInbox(),
      respond: useRespondInboxPermission(),
      optimistic: useInboxOptimisticState(),
    }), { wrapper });

    await act(async () => {
      await result.current.respond.mutateAsync({
        permission: sampleInbox.items[0].permission!,
        reply: 'once',
      });
    });

    const key = inboxPermissionKey(sampleInbox.items[0].permission!);
    expect(result.current.optimistic.dismissed.get(key)?.status).toBe('settled');
    expect(result.current.inbox.data?.items.map((i) => i.id)).toEqual(['i2']);
  });
});
