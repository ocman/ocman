// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderHook } from '@testing-library/react';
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
