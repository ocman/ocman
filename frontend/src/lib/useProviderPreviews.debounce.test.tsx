// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import { useProviderPreviews } from './useProviderPreviews';
import * as previews from './previews';

describe('useProviderPreviews debounce and pending-state timing', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('does not scan or set pendingCandidates for superseded text before debounce settles', async () => {
    const config: previews.PreviewConfig = {
      providers: [{
        id: 'github',
        name: 'GitHub',
        hosts: ['github.com'],
        configured: true,
        token: false,
        oauth: false,
        accounts: [],
      }],
      rules: [],
      hostKinds: [],
    };
    const loadConfigSpy = vi.spyOn(previews, 'loadPreviewConfig').mockResolvedValue(config);
    const candidatesSpy = vi.spyOn(previews, 'previewCandidates');

    let finishResolve!: (items: previews.PreviewResult[]) => void;
    const resolveSpy = vi.spyOn(previews, 'resolvePreviews').mockImplementation(
      () => new Promise<previews.PreviewResult[]>((r) => { finishResolve = r; }),
    );

    const { result, rerender } = renderHook(({ text }) => useProviderPreviews(text), {
      initialProps: { text: 'https://github.com/o/r/pull/1' },
    });

    // Advance partway through the 280ms debounce: nothing scanned or pending yet.
    await act(async () => { await vi.advanceTimersByTimeAsync(150); });
    expect(loadConfigSpy).not.toHaveBeenCalled();
    expect(candidatesSpy).not.toHaveBeenCalled();
    expect(result.current.pendingCandidates).toEqual([]);

    // Supersede text before debounce fires: prior text must never be scanned.
    rerender({ text: 'https://github.com/o/r/pull/2' });
    await act(async () => { await vi.advanceTimersByTimeAsync(200); });
    expect(candidatesSpy).not.toHaveBeenCalled();
    expect(result.current.pendingCandidates).toEqual([]);

    // Let the settled text pass the 280ms debounce while resolvePreviews is held.
    await act(async () => { await vi.advanceTimersByTimeAsync(100); });
    expect(candidatesSpy).toHaveBeenCalledTimes(1);
    expect(candidatesSpy).toHaveBeenCalledWith('https://github.com/o/r/pull/2', config);
    expect(result.current.pendingCandidates.length).toBeGreaterThan(0);
    expect(resolveSpy).toHaveBeenCalledTimes(1);

    // Resolve and verify pendingCandidates clears.
    await act(async () => {
      finishResolve([{
        provider: 'github',
        kind: 'pr',
        id: 'o/r#2',
        url: 'https://github.com/o/r/pull/2',
        title: 'PR 2',
        state: 'open',
      } as previews.PreviewResult]);
      await Promise.resolve();
    });
    expect(result.current.pendingCandidates).toEqual([]);
    expect(result.current.previews).toHaveLength(1);
  });
});
