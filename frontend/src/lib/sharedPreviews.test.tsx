// @vitest-environment jsdom
import { act, renderHook, waitFor } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';
import { beginLinkedPRRead } from './linkedPRState';
import { PREVIEW_AUTH_EVENT, type PreviewResult } from './previews';
import type { PRLink } from './prWorkflowApi';
import { queryClient } from './queryClient';
import { beginPreviewRead, previewReadIsCurrent, publishPreview, useSharedPreview } from './sharedPreviews';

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

it.each(['closed', 'draft', 'open'] as const)('updates a conversation preview when its sidebar observes %s', async status => {
  const preview: PreviewResult = {
    provider: 'forgejo:forge.example:443', kind: 'pr', id: 'team/repo#42',
    url: 'https://forge.example:443/team/repo/pulls/42', title: 'Linked', state: 'ok',
    status: status === 'open' ? 'Closed' : 'Open', updatedAt: '2026-01-01', headSha: 'old', stale: true,
    checks: { state: 'success', checks: [] },
  };
  const expected = { closed: 'Closed', draft: 'Draft', open: 'Open' };
  publishPreview('local', preview, beginPreviewRead());
  const { result } = renderHook(() => ({
    matching: useSharedPreview('local', preview),
    otherOwner: useSharedPreview('other', preview),
    newer: useSharedPreview('local', { ...preview, url: preview.url + '#details', updatedAt: '2026-02-01' }),
  }));
  expect(result.current.matching.status).toBe(preview.status);
  act(() => beginLinkedPRRead(queryClient)([{ remoteId: 'local', remote: { host: 'forge.example:443', repo: 'team/repo' }, number: 42,
    pr: { status, updatedAt: '2026-01-02', headSha: 'new' } } as PRLink]));
  await waitFor(() => expect(result.current.matching).toMatchObject({
    status: expected[status], updatedAt: '2026-01-02', headSha: 'new', stale: false,
  }));
  expect(result.current.matching.checks).toBeUndefined();
  expect(result.current.otherOwner).toBe(preview);
  expect(result.current.newer.status).toBe(preview.status);
});

it('keeps a rate-limited preview stale until a newer successful status read', async () => {
  const preview: PreviewResult = {
    provider: 'github', kind: 'pr', id: 'team/repo#42',
    url: 'https://github.com/team/repo/pull/42', title: 'Linked', state: 'ok',
    status: 'Open', updatedAt: '2026-01-01', stale: true,
  };
  const links = [{ remoteId: 'local', remote: { host: 'github.com', repo: 'team/repo' }, number: 42,
    pr: { status: 'draft', updatedAt: preview.updatedAt } } as PRLink];
  const slowRead = beginLinkedPRRead(queryClient);
  const previewRead = beginPreviewRead();
  publishPreview('local', preview, previewRead);
  const { result } = renderHook(() => useSharedPreview('local', preview));
  expect(result.current.stale).toBe(true);
  act(() => slowRead(links));
  await waitFor(() => expect(result.current.status).toBe('Draft'));
  expect(result.current.stale).toBe(true);

  act(() => beginLinkedPRRead(queryClient)(links));
  await waitFor(() => expect(result.current.stale).toBe(false));
});

it('invalidates in-flight preview reads when preview authentication changes', () => {
  const preview: PreviewResult = {
    provider: 'github', kind: 'pr', id: 'team/repo#42',
    url: 'https://github.com/team/repo/pull/42', title: 'Linked', state: 'ok',
  };
  const read = beginPreviewRead();
  publishPreview('local', preview, read);
  expect(queryClient.getQueriesData({ queryKey: ['link-preview'] })).toHaveLength(1);

  window.dispatchEvent(new Event(PREVIEW_AUTH_EVENT));
  expect(previewReadIsCurrent(read)).toBe(false);
  publishPreview('local', preview, read);
  expect(queryClient.getQueriesData({ queryKey: ['link-preview'] })).toHaveLength(0);
  expect(previewReadIsCurrent(beginPreviewRead())).toBe(true);
});
