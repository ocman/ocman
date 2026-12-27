import { useCallback, useEffect, useRef, useState } from 'react';
import { getCachedPRChecks } from './prChecksCache';
import { fetchPreviewChecks, type PreviewResult } from './previews';
import { previewChecksKeys } from './sharedPreviews';
import { CI_LABEL, usePRChecks } from './usePRChecks';

export function usePreviewCI(preview: PreviewResult, owner: string, refreshOnMount: boolean, onReappear?: () => void) {
  const ref = useRef<HTMLSpanElement>(null);
  const [visible, setVisible] = useState(() => typeof IntersectionObserver === 'undefined');
  const merged = preview.status === 'Merged';
  useEffect(() => {
    if (!ref.current || typeof IntersectionObserver === 'undefined') return;
    let seen = false;
    let wasVisible = false;
    const observer = new IntersectionObserver((entries) => {
      const entry = entries[entries.length - 1];
      if (entry) {
        if (entry.isIntersecting && seen && !wasVisible && !merged) onReappear?.();
        seen ||= entry.isIntersecting;
        wasVisible = entry.isIntersecting;
        setVisible(entry.isIntersecting);
      }
    });
    observer.observe(ref.current);
    return () => observer.disconnect();
  }, [onReappear, merged]);
  const url = preview.url!;
  const sha = preview.headSha ?? '';
  const [key, requestKey] = previewChecksKeys(preview, url, owner);
  const loadChecks = useCallback((signal: AbortSignal, refresh: boolean) => fetchPreviewChecks(url, sha, owner, signal, refresh), [url, sha, owner]);
  const checks = usePRChecks(key, requestKey, visible && !!sha && !merged, loadChecks, refreshOnMount);
  const saved = merged ? preview.checks ?? (sha ? getCachedPRChecks(key) : undefined) : undefined;
  const failed = !saved && checks.error;
  // True from the first render, before a fetch starts, until a result or error arrives.
  const unresolved = !!sha && !merged && !checks.loaded && !checks.error;
  const state = failed ? 'unknown' : saved?.state ?? checks.state;
  const label = unresolved || (!saved && checks.loading && !checks.loaded) ? 'Loading checks…' : failed ? 'Failed to load checks' : CI_LABEL[state];
  const icon = failed ? 'bi-exclamation-circle' : state === 'success' ? 'bi-check-circle' : state === 'failure' ? 'bi-x-circle' : state === 'pending' ? 'bi-circle-half' : 'bi-question-circle';
  return { ref, visible, unresolved, state, label, icon, checks: failed ? undefined : saved?.checks ?? checks.checks };
}
