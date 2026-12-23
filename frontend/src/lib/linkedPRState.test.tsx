// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, renderHook, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { beginLinkedPRRead, useLinkedPRState } from './linkedPRState';
import { beginForgeStatusRead, forgeStatusKey, publishForgeStatus } from './forgeItemStatus';
import type { PRLink } from './prWorkflowApi';

it.each([
  ['merged', '', 'merged'],
  ['closed', '2026-02-01', 'closed'],
  ['closed', '2026-01-01', 'open'],
  ['closed', '2025-12-01', 'open'],
] as const)('compares late %s dated %s against a later request for Open', (status, updatedAt, expected) => {
  const client = new QueryClient();
  const link = { remote: { host: 'example.com', repo: 'team/app' }, number: 42, pr: { status: 'open', updatedAt: '2026-01-01' } } as PRLink;
  const delayed = beginLinkedPRRead(client);
  beginLinkedPRRead(client)([link]);
  delayed([{ ...link, pr: { ...link.pr, status, updatedAt } }]);
  const { result } = renderHook(() => useLinkedPRState([link]), {
    wrapper: ({ children }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
  });
  expect(result.current[0]?.pr.status).toBe(expected);
});

it('does not present a display-only refresh as verified linked metadata', async () => {
  const client = new QueryClient();
  const link = { remoteId: 'local', remote: { host: 'github.com', repo: 'team/app' }, number: 42,
    pr: { status: 'open', updatedAt: '2026-01-01' } } as PRLink;
  publishForgeStatus(client, 'pr', link.remoteId,
    { ...link.pr, host: link.remote.host, repo: link.remote.repo, number: link.number, status: 'merged', updatedAt: '2026-02-01' },
    beginForgeStatusRead());
  expect(client.getQueryData(forgeStatusKey('pr', link.remoteId, { ...link.remote, number: link.number }))).toMatchObject({ status: 'merged' });
  const { result } = renderHook(() => useLinkedPRState([link]), {
    wrapper: ({ children }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
  });
  expect(result.current[0]).toBeUndefined();
});

it('shows a confirmed merge for the same PR across owners without sharing their metadata', async () => {
  const client = new QueryClient();
  const link = { remoteId: 'local', remote: { host: 'github.com', repo: 'team/app' }, number: 42, pr: { status: 'open', title: 'Local title', updatedAt: '2026-01-01' }, watching: true } as PRLink;
  const remote = { ...link, remoteId: 'remote', remote: { ...link.remote, repo: 'Team/App' }, pr: { ...link.pr, title: 'Remote title' } };
  const unrelated = { ...remote, number: 43 };
  beginLinkedPRRead(client)([link, remote, unrelated]);
  const { result } = renderHook(() => useLinkedPRState([link, remote, unrelated]), {
    wrapper: ({ children }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
  });
  act(() => beginLinkedPRRead(client)([{ ...link, pr: { ...link.pr, status: 'merged' }, watching: false }]));
  // An owner that hasn't refreshed its snapshot yet cannot undo the update.
  act(() => beginLinkedPRRead(client)([remote]));
  await waitFor(() => expect(result.current.map(item => item?.pr.status)).toEqual(['merged', 'merged', 'open']));
  expect(result.current[1]?.pr.title).toBe('Remote title');
  expect(result.current[1]?.watching).toBe(true);
});

it('retains a confirmed merge after navigating away, but not the owner metadata', () => {
  vi.useFakeTimers();
  try {
    const client = new QueryClient({ defaultOptions: { queries: { gcTime: 10 } } });
    const link = { remoteId: 'local', remote: { host: 'example.com', repo: 'team/app' }, number: 42, pr: { status: 'open', title: 'Saved title' } } as PRLink;
    const wrapper = ({ children }: { children: React.ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
    const first = renderHook(() => useLinkedPRState([link]), { wrapper });
    act(() => beginLinkedPRRead(client)([{ ...link, pr: { ...link.pr, status: 'merged', title: 'Fresh title' } }]));
    first.unmount();
    // Record a merge while no linked view is mounted, too.
    const second = { ...link, number: 43 };
    beginLinkedPRRead(client)([{ ...second, pr: { ...second.pr, status: 'merged' } }]);
    act(() => vi.advanceTimersByTime(20));
    const { result } = renderHook(() => useLinkedPRState([link, second]), { wrapper });
    expect(result.current.map(item => item?.pr.status)).toEqual(['merged', 'merged']);
    expect(result.current[0]?.pr.title).toBe('Saved title');
  } finally {
    vi.useRealTimers();
  }
});
