// @vitest-environment jsdom
import type { ReactNode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { InboxResponse } from './api';
import { resetInboxOptimistic, useInboxPermissionError } from './inboxOptimistic';
import { useInbox, useRespondInboxPermission } from './queries';

const respondPermission = vi.fn();

vi.mock('./api', () => ({
  api: {
    inbox: vi.fn().mockResolvedValue({ items: [], unreadTotal: 0 }),
    respondPermission: (...args: unknown[]) => respondPermission(...args),
  },
}));

vi.mock('./useGlobalEvents', () => ({
  onInboxChanged: () => () => {},
  onSseConnect: () => () => {},
}));

describe('useRespondInboxPermission', () => {
  beforeEach(() => {
    respondPermission.mockReset();
    resetInboxOptimistic();
  });

  it('optimistically hides only the replied permission, preserves concurrent pins on rollback, and keeps failure error visible', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const initial: InboxResponse = {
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
    client.setQueryData(['inbox'], initial);

    let rejectPost!: (err: Error) => void;
    respondPermission.mockReturnValueOnce(new Promise((_res, rej) => { rejectPost = rej; }));

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(() => ({
      inbox: useInbox(),
      respond: useRespondInboxPermission(),
      error: useInboxPermissionError('perm-1'),
    }), { wrapper });

    let promise!: Promise<unknown>;
    await act(async () => {
      promise = result.current.respond.mutateAsync({
        permission: initial.items[0].permission!,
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
    expect(result.current.error).toBe('Could not send your response. Please try again.');
  });
});
