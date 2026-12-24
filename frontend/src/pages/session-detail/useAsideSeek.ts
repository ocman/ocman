import { useCallback, useEffect, useState } from 'react';
import type { ReadingSeekResult } from './readingHistory';

/**
 * Loads the part of the history that shows a side question asked before the
 * loaded messages. One bounded search per request: `failed` means the card is
 * still out of view, and only `retry` looks again.
 *
 * `at` is when it was asked, undefined while that is unknown; `loaded` says its
 * place in the history is there.
 */
export function useAsideSeek<T extends object>(target: T | null, at: number | undefined, loaded: boolean,
  seek?: (target: { at: number }, signal: AbortSignal) => Promise<ReadingSeekResult>) {
  const [reached, setReached] = useState<T | null>(null);
  const [searched, setSearched] = useState<T | null>(null);
  // Later trimming of old history must not bring the card back.
  if (target && at !== undefined && loaded && reached !== target) setReached(target);
  const wanted = target && at !== undefined && !loaded && reached !== target;
  const failed = !!wanted && searched === target;
  useEffect(() => {
    if (!wanted || failed || !seek) return;
    const controller = new AbortController();
    void seek({ at }, controller.signal).then((result) => {
      if (!controller.signal.aborted && result !== 'aborted') setSearched(target);
    });
    return () => controller.abort();
  }, [wanted, failed, target, at, seek]);
  return { failed, retry: useCallback(() => setSearched(null), []) };
}
