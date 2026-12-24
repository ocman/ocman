import { useCallback, useEffect, useMemo } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { asidesAPI, isAnswering, type Aside, type AsideDraft, type AsideOperation, type AsideResult, type AsidesContextValue } from './asides';
import { pollingQuery, pollInterval } from './resilientPolling';
import { onAsidesChanged, onSseConnect } from './useGlobalEvents';

/** Events cover this machine; polling while something runs also covers remote owners. */
const ANSWERING_POLL_MS = 2_000;
/** Another machine can share or reply on its own, which this one gets no event for. */
const REMOTE_POLL_MS = 15_000;

/** The conversation's side questions. They live on its owner and never touch the main thread. */
export function useAsides(id: string | undefined, platform: string | undefined, canAsk: boolean, remote = false) {
  const client = useQueryClient();
  const queryKey = useMemo(() => ['asides', id, platform], [id, platform]);
  const polling = pollingQuery((signal) => asidesAPI.list(id!, platform!, signal), ANSWERING_POLL_MS);
  const query = useQuery<Aside[]>({
    queryKey,
    enabled: !!id && !!platform,
    queryFn: polling.queryFn,
    refetchInterval: (current) => current.state.data?.some(isAnswering) ? polling.refetchInterval(current)
      : remote && current.state.data?.length ? pollInterval(REMOTE_POLL_MS)(current) : false,
    // A platform switch keeps the conversation, so keep its cards on screen.
    placeholderData: (previous, previousQuery) => previousQuery?.queryKey[1] === id ? previous : undefined,
  });

  useEffect(() => {
    if (!id) return;
    const refresh = () => { void client.invalidateQueries({ queryKey: ['asides', id] }); };
    const stopChanged = onAsidesChanged((changed) => { if (changed === id) refresh(); });
    const stopConnect = onSseConnect(refresh);
    return () => { stopChanged(); stopConnect(); };
  }, [client, id]);

  const settle = useCallback(async (request: Promise<AsideResult>) => {
    const { asides, number } = await request;
    // Replies can arrive out of order, so take only the card this one changed
    // and read the rest again. That also replaces an older read in flight.
    await client.cancelQueries({ queryKey });
    client.setQueryData<Aside[]>(queryKey, (current) => {
      const changed = asides.find((aside) => aside.number === number);
      if (!current || !changed) return current ?? asides;
      return [...current.filter((aside) => aside.number !== number), changed].sort((a, b) => a.number - b.number);
    });
    void client.invalidateQueries({ queryKey });
    return number;
  }, [client, queryKey]);

  const operate = useCallback((number: number, operation: AsideOperation, question?: string) =>
    settle(asidesAPI.operate(id!, platform!, number, operation, question)), [settle, id, platform]);
  const ask = useCallback((draft: AsideDraft) => draft.number === undefined
    ? settle(asidesAPI.ask(id!, platform!, draft.question))
    : operate(draft.number, 'reply', draft.question), [settle, operate, id, platform]);

  const { refetch } = query;
  const refresh = useCallback(async () => {
    const { data, isError } = await refetch();
    return isError || !data ? undefined : new Map(data.map((aside) => [aside.number, aside]));
  }, [refetch]);

  const asides = query.data;
  const context = useMemo<AsidesContextValue>(() => ({
    byNumber: new Map(asides?.map((aside) => [aside.number, aside])), canAsk, scope: id ?? '', operate, refresh,
  }), [asides, canAsk, id, operate, refresh]);
  return { asides, context, ask, failed: query.isError && !asides, reload: query.refetch };
}
