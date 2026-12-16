// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, renderHook, waitFor } from '@testing-library/react';
import { expect, it } from 'vitest';
import { beginLinkedPRRead, useLinkedPRState } from './linkedPRState';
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

it('shows a confirmed merge for the same PR across owners without sharing their metadata', async () => {
  const client = new QueryClient();
  const link = { remoteId: 'local', remote: { host: 'example.com', repo: 'team/app' }, number: 42, pr: { status: 'open', title: 'Local title', updatedAt: '2026-01-01' }, watching: true } as PRLink;
  const remote = { ...link, remoteId: 'remote', pr: { ...link.pr, title: 'Remote title' } };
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
