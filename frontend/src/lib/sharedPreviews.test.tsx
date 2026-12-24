// @vitest-environment jsdom
import { act, renderHook, waitFor } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';
import { beginLinkedPRRead } from './linkedPRState';
import type { PreviewResult } from './previews';
import type { PRLink } from './prWorkflowApi';
import { queryClient } from './queryClient';
import { beginPreviewRead, publishPreview, useSharedPreview } from './sharedPreviews';

afterEach(() => queryClient.clear());

it.each(['forge.example', 'forge.example:443', 'forge.example:8443'])('updates a cached Open Forgejo preview on %s after a confirmed merge', async host => {
  const preview = (id: number, authority = host): PreviewResult => ({ provider: `forgejo:${authority}`, kind: 'pr', id: `team/repo#${id}`,
    url: `https://${authority}/team/repo/pulls/${id}`, title: 'Linked', state: 'ok', status: 'Open' });
  const linked = preview(42);
  const otherNumber = preview(43);
  const otherHost = preview(42, 'other.example');
  for (const item of [linked, otherNumber, otherHost]) publishPreview('local', item, beginPreviewRead());
  const { result } = renderHook(() => [
    useSharedPreview('local', linked).status,
    useSharedPreview('local', otherNumber).status,
    useSharedPreview('local', otherHost).status,
  ]);
  expect(result.current).toEqual(['Open', 'Open', 'Open']);
  act(() => beginLinkedPRRead(queryClient)([{ remoteId: 'local', remote: { host, repo: 'team/repo' }, number: 42,
    pr: { status: 'merged', updatedAt: '2026-01-01' } } as PRLink]));
  await waitFor(() => expect(result.current).toEqual(['Merged', 'Open', 'Open']));
});
