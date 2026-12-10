import { useEffect, useLayoutEffect, useRef, useState } from 'react';

type Load<T> = { data?: T; error?: string };

// Fetch once per key change, dropping stale responses.
export function useLoad<T>(key: string, load: (signal: AbortSignal) => Promise<T>): Load<T> & { loading: boolean } {
  const [state, setState] = useState<Load<T> & { key?: string }>({});
  const loadRef = useRef(load);
  useLayoutEffect(() => { loadRef.current = load; });
  useEffect(() => {
    const ctrl = new AbortController();
    loadRef.current(ctrl.signal).then(
      (data) => { if (!ctrl.signal.aborted) setState({ key, data }); },
      (err: unknown) => { if (!ctrl.signal.aborted) setState({ key, error: err instanceof Error ? err.message : String(err) }); },
    );
    return () => ctrl.abort();
  }, [key]);
  return state.key === key ? { ...state, loading: false } : { loading: true };
}
