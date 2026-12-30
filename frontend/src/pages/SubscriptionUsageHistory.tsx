import { useEffect, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import './SubscriptionUsage.css';
import './SubscriptionBurndown.css';
import { SelectField } from '../components/Control';
import { RefreshButton } from '../components/RefreshButton';
import { ChartSkeleton } from './dashboard/shared';
import { EmptyState } from '../components/EmptyState';
import { InlineAlert } from '../components/InlineAlert';
import { PageState } from '../components/PageState';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '../components/Tabs';
import { SERIES_COLORS } from '../lib/chartConfig';
import { useProviderUsageHistory } from '../lib/providerUsageHistory';
import { accountColorSlots } from '../lib/subscriptionBurndown';
import { subscriptionHistorySeries } from '../lib/subscriptionHistorySeries';
import { SubscriptionBurndown } from './SubscriptionBurndown';
import { SubscriptionComparison } from './SubscriptionComparison';

export function SubscriptionUsageHistory() {
  const [params, setParams] = useSearchParams();
  const raw = Number(params.get('subscriptionDays') || '7');
  const days = [0, 1, 7, 30, 90, 365].includes(raw) ? raw : 7;
  const history = useProviderUsageHistory(days);
  const groups = history.data ? subscriptionHistorySeries(history.data) : [];
  const view = params.get('subscriptionView') === 'compare' ? 'compare' : 'burndown';
  const projectionType = params.get('subscriptionProjection') === 'recent' ? 'recent' : 'average';
  const [clock, setClock] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setClock(Date.now()), 60_000);
    return () => clearInterval(timer);
  }, []);
  // Not only the fetch time: readings must also age while refreshes fail.
  const now = Math.max(clock, history.dataUpdatedAt || 0);
  const setParam = (name: string, value: string) => setParams(previous => {
    const next = new URLSearchParams(previous);
    next.set(name, value);
    return next;
  });
  const charts = {
    groups,
    colors: new Map([...accountColorSlots(groups.map(group => group.id))].map(([id, slot]) => [id, SERIES_COLORS[Math.min(slot, SERIES_COLORS.length - 1)]])),
    range: {
      days, now,
      min: days > 0 ? now - days * 86_400_000 : Math.min(now - 3_600_000, ...groups.flatMap(group => group.series.map(series => series.data[0]?.x ?? now))),
      sampleIntervalMs: history.data?.sampleIntervalMs ?? 0,
    },
  };
  return <div className="subscription-content">
    <div className="subscription-page-heading">
      <div><h2>Subscription burndown</h2><p>Quota and budget readings on this machine. Five-minute readings for 30 days, then one snapshot per hour. Gaps indicate missing readings or quota resets.</p></div>
      <label>Period <SelectField aria-label="History period" value={days} onChange={event => setParam('subscriptionDays', event.target.value)}>
        <option value="1">Last 24 hours</option><option value="7">Last 7 days</option><option value="30">Last 30 days</option>
        <option value="90">Last 90 days</option><option value="365">Last year</option><option value="0">All history</option>
      </SelectField></label>
      <RefreshButton size="small" onClick={() => void history.refetch()} loading={history.isFetching} />
    </div>
    {history.error && (history.data
      ? <InlineAlert compact tone="warning" onRetry={() => void history.refetch()} retrying={history.isFetching}>{history.error.message}</InlineAlert>
      : <PageState error title="Subscription history unavailable" description={history.error.message} onRetry={() => void history.refetch()} retrying={history.isFetching} />)}
    {history.isLoading && !history.data && <ChartSkeleton label="Loading subscription history" />}
    {history.data && groups.length === 0 && <EmptyState>No quota windows or budgets recorded yet. History starts with the next successful platform reading.</EmptyState>}
    {groups.length > 0 && <Tabs value={view} onValueChange={value => setParam('subscriptionView', value)}>
      <TabsList aria-label="Subscription views" className="subscription-tabs">
        <TabsTrigger value="burndown">Burndown</TabsTrigger><TabsTrigger value="compare">Compare accounts</TabsTrigger>
      </TabsList>
      <TabsContent value="burndown"><SubscriptionBurndown {...charts} projectionType={projectionType} onProjectionChange={value => setParam('subscriptionProjection', value)} /></TabsContent>
      <TabsContent value="compare"><SubscriptionComparison {...charts} /></TabsContent>
    </Tabs>}
  </div>;
}
