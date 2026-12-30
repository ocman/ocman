// @vitest-environment jsdom
import { act, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { PreviewRefreshButton } from '../components/PreviewRefreshButton';
import { beginLinkedPRRead } from './linkedPRState';
import { clearPRChecksCache } from './prChecksCache';
import { reloadPreview, resolvePreviews, type PreviewResult } from './previews';
import type { PRLink } from './prWorkflowApi';
import { queryClient } from './queryClient';
import { beginPreviewRead, publishPreview, useSharedPreview } from './sharedPreviews';
import { useProviderPreviews } from './useProviderPreviews';

vi.mock('./previews', async (importOriginal) => ({
  ...await importOriginal<typeof import('./previews')>(),
  loadPreviewConfig: vi.fn().mockResolvedValue(null),
  resolvePreviews: vi.fn(),
  reloadPreview: vi.fn(),
}));

const stale: PreviewResult = {
  provider: 'github', kind: 'pr', id: 'team/repo#42',
  url: 'https://github.com/team/repo/pull/42', title: 'Linked', state: 'ok',
  status: 'Open', updatedAt: '2026-01-01', stale: true,
};
const links = [{ remoteId: 'local', remote: { host: 'github.com', repo: 'team/repo' }, number: 42,
  pr: { status: 'draft', updatedAt: stale.updatedAt } } as PRLink];
const shared = () => renderHook(() => useSharedPreview('local', stale)).result;

beforeEach(() => { vi.mocked(resolvePreviews).mockReset(); vi.mocked(reloadPreview).mockReset(); });
afterEach(() => queryClient.clear());

/** The sidebar read started before the failure must not verify; a later one must. */
async function expectVerifiedOnlyByLaterRead(earlierRead: (links: PRLink[]) => void) {
  const result = shared();
  act(() => earlierRead(links));
  await waitFor(() => expect(result.current.status).toBe('Draft'));
  expect(result.current.stale).toBe(true);
  act(() => beginLinkedPRRead(queryClient)(links));
  await waitFor(() => expect(result.current.stale).toBe(false));
}

it.each([
  ['a cached fallback', () => Promise.resolve([stale])],
  ['a rejected request', () => Promise.reject(new Error('offline'))],
])('stays stale when a sidebar read predates a manual refresh that fails with %s', async (_name, reload) => {
  publishPreview('local', stale, beginPreviewRead());
  const earlierRead = beginLinkedPRRead(queryClient);
  vi.mocked(reloadPreview).mockImplementation(reload);
  render(<PreviewRefreshButton preview={stale} owner="local" />);
  fireEvent.click(screen.getByRole('button', { name: 'Refresh preview' }));
  await screen.findByText('Preview refresh failed');
  await expectVerifiedOnlyByLaterRead(earlierRead);
});

it.each<[string, Partial<PreviewResult>]>([
  ['an error', { state: 'error' }],
  ['a rate limit', { state: 'rate_limited' }],
  ['an older cached copy', { updatedAt: '2025-12-31' }],
])('stays stale when a sidebar read predates a lookup answered with %s', async (_name, failure) => {
  publishPreview('local', stale, beginPreviewRead());
  const earlierRead = beginLinkedPRRead(queryClient);
  publishPreview('local', { ...stale, ...failure }, beginPreviewRead());
  await expectVerifiedOnlyByLaterRead(earlierRead);
});

it('stays stale when a sidebar read predates a failed background refresh', async () => {
  vi.mocked(resolvePreviews).mockResolvedValueOnce([stale]).mockRejectedValueOnce(new Error('offline'));
  const { result } = renderHook(() => useProviderPreviews(stale.url!));
  await waitFor(() => expect(result.current.previews).toHaveLength(1));
  const earlierRead = beginLinkedPRRead(queryClient);
  await act(async () => clearPRChecksCache(['github.com/team/repo']));
  await waitFor(() => expect(resolvePreviews).toHaveBeenCalledTimes(2));
  await act(async () => {});
  await expectVerifiedOnlyByLaterRead(earlierRead);
});

it('keeps newer data from a lookup that predates a failed refresh, still marked stale', async () => {
  publishPreview('local', stale, beginPreviewRead());
  const earlierRead = beginPreviewRead();
  publishPreview('local', { ...stale, state: 'error' }, beginPreviewRead());
  const result = shared();
  const fresh = { ...stale, stale: undefined, status: 'Closed', updatedAt: '2026-01-02' };
  act(() => publishPreview('local', fresh, earlierRead));
  await waitFor(() => expect(result.current).toMatchObject({ status: 'Closed', stale: true }));
  act(() => publishPreview('local', fresh, beginPreviewRead()));
  await waitFor(() => expect(result.current.stale).toBeFalsy());
});

it('accepts a sidebar read that began during a refresh that later fails', async () => {
  publishPreview('local', stale, beginPreviewRead());
  let fail!: (error: Error) => void;
  vi.mocked(reloadPreview).mockImplementation(() => new Promise((_resolve, reject) => { fail = reject; }));
  render(<PreviewRefreshButton preview={stale} owner="local" />);
  fireEvent.click(screen.getByRole('button', { name: 'Refresh preview' }));
  // The failure says nothing about this newer, successful answer from the forge.
  const overlappingRead = beginLinkedPRRead(queryClient);
  await act(async () => fail(new Error('offline')));
  await screen.findByText('Preview refresh failed');
  const result = shared();
  expect(result.current.stale).toBe(true);
  act(() => overlappingRead(links));
  await waitFor(() => expect(result.current).toMatchObject({ status: 'Draft', stale: false }));
});
