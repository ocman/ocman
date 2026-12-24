// @vitest-environment jsdom
import { act, renderHook } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import type { ReadingSeekResult } from './readingHistory';
import { useAsideSeek } from './useAsideSeek';

it('searches once per request and again only on retry', async () => {
  let settle: (result: ReadingSeekResult) => void = () => {};
  const seek = vi.fn((_: { at: number }, signal: AbortSignal) => new Promise<ReadingSeekResult>((resolve) => { void signal; settle = resolve; }));
  const target = { number: 1 };
  const { result, rerender } = renderHook(({ loaded, wanted, at, by }) => useAsideSeek(wanted, at, loaded, by),
    { initialProps: { loaded: false, wanted: target as typeof target | null, at: undefined as number | undefined, by: undefined as typeof seek | undefined } });
  rerender({ loaded: false, wanted: target, at: 5, by: undefined }); // history is not ready
  expect(seek).not.toHaveBeenCalled();
  rerender({ loaded: false, wanted: target, at: 5, by: seek });
  rerender({ loaded: false, wanted: target, at: 5, by: seek });
  expect(seek).toHaveBeenCalledExactlyOnceWith({ at: 5 }, expect.any(AbortSignal));
  expect(result.current.failed).toBe(false);
  await act(async () => settle('failed'));
  expect(result.current.failed).toBe(true);
  expect(seek).toHaveBeenCalledTimes(1);
  act(() => result.current.retry());
  expect(result.current.failed).toBe(false);
  expect(seek).toHaveBeenCalledTimes(2);
  await act(async () => settle('found'));
  rerender({ loaded: true, wanted: target, at: 5, by: seek });
  // Trimming the history later must not pull the card back into view.
  rerender({ loaded: false, wanted: target, at: 5, by: seek });
  expect(seek).toHaveBeenCalledTimes(2);
  expect(result.current.failed).toBe(false);
  // Another request starts over, and leaving stops it.
  rerender({ loaded: false, wanted: { number: 1 }, at: 5, by: seek });
  expect(seek).toHaveBeenCalledTimes(3);
  rerender({ loaded: false, wanted: null, at: 5, by: seek });
  expect(seek.mock.calls[2][1].aborted).toBe(true);
  await act(async () => settle('failed'));
  expect(result.current.failed).toBe(false);
});
