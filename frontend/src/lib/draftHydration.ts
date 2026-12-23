import { create } from 'zustand';

/**
 * Whether this tab still waits for its first read of the draft database. Until
 * that settles the in-memory snapshots look empty rather than unknown, so
 * nothing may initialize, edit, import or migrate a draft from them.
 */
export const useDraftHydration = create<{ pending: boolean }>(() => ({ pending: false }));

let settled: Promise<void> | undefined;

/** A failed read settles too: drafts then live in memory only. */
export function trackDraftHydration(work: Promise<unknown>): Promise<void> {
  useDraftHydration.setState({ pending: true });
  const done = () => { useDraftHydration.setState({ pending: false }); };
  return settled = work.then(done, done);
}

/** Undefined once drafts are known, so ready callers need not yield. */
export const pendingDraftHydration = () => useDraftHydration.getState().pending ? settled : undefined;
