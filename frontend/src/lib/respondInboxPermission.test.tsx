// @vitest-environment jsdom
import type { ReactNode } from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { InboxResponse } from './api';
import { useRespondInboxPermission } from './queries';

const respondPermission = vi.fn();

vi.mock('./api', () => ({
  api: {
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
  });

  it('optimistically removes the permission item and rolls back on failure', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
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
    const { result } = renderHook(() => useRespondInboxPermission(), { wrapper });

    let promise!: Promise<unknown>;
    await act(async () => {
      promise = result.current.mutateAsync({
        permission: initial.items[0].permission!,
        reply: 'once',
      }).catch(() => {});
    });

    // Dismissed immediately before POST settles.
    const optimistic = client.getQueryData<InboxResponse>(['inbox']);
    expect(optimistic?.items.map((i) => i.id)).toEqual(['i2']);
    expect(optimistic?.unreadTotal).toBe(1);

    await act(async () => {
      rejectPost(new Error('network error'));
      await promise;
    });

    // Rolled back on error.
    expect(client.getQueryData<InboxResponse>(['inbox'])).toEqual(initial);
  });
});
