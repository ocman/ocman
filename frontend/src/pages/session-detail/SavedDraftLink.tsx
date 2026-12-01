import { useEffect, useState } from 'react';
import { InlineAlert } from '../../components/InlineAlert';
import { SkeletonLines } from '../../components/Skeleton';
import { APIError, fetchJSON } from '../../lib/api.requests';
import type { BackendConversationDraft } from '../../lib/backendConversationDrafts';
import { newSessionPath } from '../../lib/newSessionPath';
import { useStickyNavigate } from '../../lib/useStickyNavigate';

/** A shareable draft link carries only an ID. Resolve it before mounting any editor. */
export function SavedDraftLink({ id }: { id: string }) {
  const navigate = useStickyNavigate();
  const [attempt, setAttempt] = useState(0);
  const [error, setError] = useState<'missing' | 'unavailable'>();
  useEffect(() => {
    const request = new AbortController();
    void fetchJSON<BackendConversationDraft>(`/api/session-drafts/${encodeURIComponent(id)}`, request.signal).then((draft) => {
      if (request.signal.aborted) return;
      if (draft.phase === 'discarded') { setError('missing'); return; }
      if (draft.phase === 'ready') { navigate(`/session/${encodeURIComponent(id)}`, { replace: true }); return; }
      navigate(newSessionPath({ ...draft.metadata, draftId: id }), { replace: true });
    }).catch((cause: unknown) => {
      if (!request.signal.aborted) setError(cause instanceof APIError && cause.status === 404 ? 'missing' : 'unavailable');
    });
    return () => request.abort();
  }, [id, attempt, navigate]);
  if (error === 'missing') return <InlineAlert>This investigation draft is no longer available.</InlineAlert>;
  if (error === 'unavailable') return <InlineAlert onRetry={() => { setError(undefined); setAttempt((n) => n + 1); }}>Could not load the investigation draft.</InlineAlert>;
  return <SkeletonLines rows={10} label="Recovering saved conversation" testId="thread-skeleton" />;
}
