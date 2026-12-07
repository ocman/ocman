// @vitest-environment jsdom
import { act, renderHook, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { api, type Project } from './api';
import { useProjectIdentityIndex } from './useProjectIdentityIndex';

const target = { directory: '/final', remoteId: 'box', remoteName: 'Box', projectKey: 'final' };
const resolved = { key: 'final', directory: '/final', remoteId: 'box', remoteName: 'Box' };
beforeEach(() => {
  vi.restoreAllMocks();
  vi.spyOn(api, 'resolveProjectIdentities').mockImplementation(async (checkouts) => checkouts.map(() => resolved));
});

it('refetches final identities when the project catalog changes', async () => {
  const { result, rerender } = renderHook(({ projects }) => useProjectIdentityIndex(projects, [{ directory: '/source' }]), { initialProps: { projects: [target] as Array<Partial<Project> & { directory: string }> } });
  await waitFor(() => expect(result.current('/source').key).toBe('final'));
  vi.mocked(api.resolveProjectIdentities).mockResolvedValue([{ key: 'next', directory: '/next' }]);
  rerender({ projects: [{ directory: '/next', projectKey: 'next' }] });
  await waitFor(() => expect(result.current('/source').key).toBe('next'));
  expect(api.resolveProjectIdentities).toHaveBeenCalledTimes(2);
});

it('retains directory identities while resolution is pending and cancels unused requests', async () => {
  vi.mocked(api.resolveProjectIdentities).mockImplementation(() => new Promise(() => {}));
  const { result, unmount } = renderHook(() => useProjectIdentityIndex([], [{ directory: '/source' }]));
  expect(result.current('/source').directory).toBe('/source');
  const signal = vi.mocked(api.resolveProjectIdentities).mock.calls[0][1]!;
  await act(async () => unmount());
  expect(signal.aborted).toBe(true);
});

it('keeps the index stable for transcript-only renders and replaces it after resolution or catalog changes', async () => {
  const projects = [target];
  const checkouts = [{ directory: '/unresolved-stable' }];
  const { result, rerender } = renderHook(({ projects }) => useProjectIdentityIndex(projects, checkouts), { initialProps: { projects } });
  const pending = result.current;
  await waitFor(() => expect(result.current('/unresolved-stable').key).toBe('final'));
  expect(result.current).not.toBe(pending);
  const settled = result.current;
  for (let i = 0; i < 50; i++) rerender({ projects });
  expect(result.current).toBe(settled);
  rerender({ projects: [{ ...target, remoteName: 'Renamed host' }] });
  expect(result.current('/final', 'box').remoteName).toBe('Renamed host');
  expect(result.current).not.toBe(settled);
});
