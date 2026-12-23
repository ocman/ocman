import type { ReactNode } from 'react';
import { useDraftHydration } from '../lib/draftHydration';
import { InlineAlert } from './InlineAlert';

/** Holds back draft editors, which would save over drafts they cannot see yet. */
export function DraftHydrationGate({ children }: { children: ReactNode }) {
  const pending = useDraftHydration((state) => state.pending);
  if (!pending) return children;
  return <InlineAlert tone="warning">Loading saved drafts… You can write once they are ready. If this continues, close ocman and open it again.</InlineAlert>;
}
