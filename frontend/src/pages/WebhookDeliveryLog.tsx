import { useCallback, useEffect, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { Button, ButtonGroup } from '../components/Control';
import { EmptyState } from '../components/EmptyState';
import { NoticeToast } from '../components/FactoryStartedToast';
import { RefreshButton } from '../components/RefreshButton';
import { Spinner } from '../components/Spinner';
import { RoutineStateBadge } from '../components/RoutineStateBadge';
import { api } from '../lib/api';
import type { WebhookDelivery } from '../lib/api.types';
import { formatDateTimeShort } from '../lib/format';
import { deliveryHint, outcomes } from '../lib/webhookFilters';
import styles from './WebhookDeliveryLog.module.css';

function pretty(json: string) {
  try { return JSON.stringify(JSON.parse(json), null, 2); } catch { return json; }
}

export function WebhookDeliveryLog({ inboxId, deliveryId, routineName }: { inboxId: string; deliveryId?: string; routineName: (id: string) => string }) {
  const [searchParams] = useSearchParams();
  const deliveryLink = (id?: string) => {
    const params = new URLSearchParams(searchParams);
    if (id) params.set('delivery', id); else params.delete('delivery');
    return `?${params}`;
  };
  const [result, setResult] = useState<{ deliveryId?: string; rows: WebhookDelivery[] }>();
  const deliveries = result?.deliveryId === deliveryId ? result?.rows : undefined;
  const request = useRef<AbortController | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [redelivering, setRedelivering] = useState('');
  const [replayId, setReplayId] = useState('');
  const [redelivered, setRedelivered] = useState(false);
  const load = useCallback(async () => {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setLoading(true);
    setError('');
    try {
      const rows = await api.webhookInboxes.deliveries(inboxId, controller.signal, deliveryId);
      if (!controller.signal.aborted) setResult({ deliveryId, rows });
    } catch (err) {
      if (!controller.signal.aborted) setError(err instanceof Error ? err.message : 'Could not load deliveries.');
    } finally {
      if (!controller.signal.aborted) setLoading(false);
    }
  }, [inboxId, deliveryId]);
  const latestLoad = useRef(load);
  useEffect(() => { latestLoad.current = load; }, [load]);
  // eslint-disable-next-line react-hooks/set-state-in-effect -- fetch on mount/inbox change; load() sets its loading flag before the request
  useEffect(() => { void load(); return () => request.current?.abort(); }, [load]);
  const redeliver = async (deliveryId: string) => {
    if (!window.confirm('Redeliver this webhook? Every matching routine runs again.')) return;
    setRedelivering(deliveryId);
    setError('');
    try {
      const replay = await api.webhookInboxes.redeliver(inboxId, deliveryId);
      setReplayId(replay.deliveryId);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not redeliver.');
      return;
    } finally {
      setRedelivering('');
    }
    setRedelivered(true);
    if (!request.current?.signal.aborted) await latestLoad.current();
  };

  return (
    <section className={styles.deliveries} aria-labelledby="webhook-deliveries-heading">
      <header><h3 id="webhook-deliveries-heading">{deliveryId ? 'Webhook delivery' : 'Recent deliveries'}</h3><RefreshButton loading={loading} label="Refresh deliveries" onClick={() => void load()} />{deliveryId && <Link to={deliveryLink()}>Recent deliveries</Link>}</header>
      {error && <p role="alert" className={styles.error}>{error}</p>}
      {replayId && <Link to={deliveryLink(replayId)}>View replay</Link>}
      {deliveries?.length === 0 && <EmptyState>{deliveryId ? 'This delivery is unavailable.' : 'No deliveries received yet.'}</EmptyState>}
      {deliveries?.map((d) => {
        const hint = deliveryHint(d);
        const errors = d.dispatches.filter((x) => x.error).map((x) => `${routineName(x.routineId)}: ${x.error}`);
        if (d.lastError) errors.unshift(`${d.lastError} (attempt ${d.attempts})`);
        return (
          <details key={d.deliveryId} className={styles.delivery} open={deliveryId === d.deliveryId ? true : undefined}>
            <summary>
              <span>{formatDateTimeShort(d.acceptedAt)}</span>
              {hint && <code>{hint}</code>}
              <span className={styles.outcomes}>{outcomes(d, routineName).map((o) => <RoutineStateBadge key={o.label} state={o.tone}>{o.href
                ? <Link to={o.href} title="Open session" onClick={(e) => e.stopPropagation()}>{o.label} <i className="bi bi-box-arrow-up-right" aria-hidden="true" /></Link>
                : o.label}</RoutineStateBadge>)}</span>
            </summary>
            {errors.map((message) => <p key={message} className={styles.error}>{message}</p>)}
            {!deliveryId && <Link to={deliveryLink(d.deliveryId)}>Open delivery</Link>}
            {d.accepted && <ButtonGroup label="Delivery actions"><Button type="button" size="small" disabled={loading || !!redelivering} aria-busy={redelivering === d.deliveryId} onClick={() => void redeliver(d.deliveryId)}>{redelivering === d.deliveryId && <Spinner />}Redeliver</Button></ButtonGroup>}
            <h4>Headers</h4>
            <pre>{pretty(d.headers)}</pre>
            <h4>Body</h4>
            <pre>{d.accepted ? pretty(d.body) || '(empty)' : '(not decrypted)'}</pre>
          </details>
        );
      })}
      <NoticeToast open={redelivered} onOpenChange={setRedelivered} message="Webhook redelivered." />
    </section>
  );
}
