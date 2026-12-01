import { useEffect, useState } from 'react';
import { PageState } from '../../components/PageState';
import { SkeletonLines } from '../../components/Skeleton';
import { APIError } from '../../lib/api.requests';
import { loadBackendDraftConflict, recoverLinkedDraft, type BackendConversationDraft } from '../../lib/backendConversationDrafts';
import { newSessionPath } from '../../lib/newSessionPath';
import { useStickyNavigate } from '../../lib/useStickyNavigate';
import { DraftConflict } from './DraftSaveError';

/** A shareable draft link carries only an ID. Resolve it before mounting any editor. */
export function SavedDraftLink({ id }: { id: string }) {
  const navigate = useStickyNavigate();
  const [attempt, setAttempt] = useState(0);
  const [error, setError] = useState<'missing' | 'unavailable' | 'cancelled'>();
  const [conflict, setConflict] = useState<BackendConversationDraft>();
  useEffect(() => {
    const request = new AbortController();
    void loadBackendDraftConflict(id, request.signal).then(async (draft) => {
      if (request.signal.aborted) return;
      if (draft.phase === 'discarded') { setError('missing'); return; }
      if (draft.phase === 'ready') { navigate(`/session/${encodeURIComponent(id)}`, { replace: true }); return; }
      if (draft.phase === 'draft' && !await recoverLinkedDraft(draft)) {
        if (!request.signal.aborted) setConflict(draft);
        return;
      }
      if (!request.signal.aborted) navigate(newSessionPath({ ...draft.metadata, draftId: id }), { replace: true });
    }).catch((cause: unknown) => {
      if (!request.signal.aborted) setError(cause instanceof APIError && cause.status === 404 ? 'missing' : 'unavailable');
    });
    return () => request.abort();
  }, [id, attempt, navigate]);
  if (conflict) return <DraftConflict id={id} initialServer={conflict} navigate={navigate} onClose={() => { setConflict(undefined); setError('cancelled'); }} />;
  if (error === 'missing') return <PageState error title="This investigation draft is no longer available." />;
  if (error) return <PageState error={error === 'unavailable'} title={error === 'unavailable' ? 'Could not load the investigation draft.' : 'Draft conflict not resolved'}
    onRetry={() => { setError(undefined); setAttempt((n) => n + 1); }} />;
  return <SkeletonLines rows={10} label="Recovering saved conversation" testId="thread-skeleton" />;
}
