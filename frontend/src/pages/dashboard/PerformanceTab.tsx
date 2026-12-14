import { Link } from 'react-router-dom';
import { useAnalyticsView } from './analyticsView';
import { useMetrics, useMetricLogs } from '../../lib/queries';
import { InlineAlert } from '../../components/InlineAlert';
import { AnalyticsFilters } from './AnalyticsFilters';

import { ChartSkeletons } from './shared';
import { PerformanceCharts, PerformanceSummaryCards } from './StatsLogTables';

export function PerformanceTab() {
  const v = useAnalyticsView();
  const metricsQ = useMetrics({ ...v.query, retries: 1 });
  const previous = useMetrics({ ...v.query, ...v.previous }, { enabled: !!v.previous });
  const before = v.previous && previous.data?.summary;
  const metrics = metricsQ.data;
  const slow = useMetricLogs({ ...v.query, kind: 'request', order: 'duration', limit: 5 });
  return (
    <>
      <AnalyticsFilters {...v.filters(metrics)} compare />
      {before && (
        <p className="analytics-scope-note">
          Previous period · P95 {before.p95DurationMs || '—'} ms · {before.avgTokensPerSec?.toFixed(1) || '—'} tokens/s
          · {before.errorRequests} errors
        </p>
      )}
      {v.previous && previous.error && <InlineAlert>Comparison unavailable</InlineAlert>}
      {metricsQ.error instanceof Error && <InlineAlert>{metricsQ.error.message}</InlineAlert>}
      {metricsQ.isLoading && !metrics && (
        <ChartSkeletons
          labels={[
            'Loading waiting time',
            'Loading throughput',
            'Loading request latency',
            'Loading error rate',
            'Loading cache efficiency',
            'Loading stop reasons',
          ]}
        />
      )}
      {metrics && (
        <>
          <PerformanceSummaryCards metrics={metrics} />
          <PerformanceCharts metrics={metrics} />
          <section className="an-ranking">
            <h3>Slowest requests</h3>
            {slow.error && <InlineAlert>{slow.error.message}</InlineAlert>}
            {slow.data?.requests?.map((r) => (
              <Link
                className="an-rank"
                key={JSON.stringify([r.sessionId, r.id])}
                to={v.link('logs', {
                  log: 'request',
                  focus: 1,
                  exactDir: undefined,
                  search: undefined,
                  sid: r.sessionId,
                  request: r.id,
                })}
              >
                <span>
                  {r.model} · {r.id}
                </span>
                {r.durationMs} ms →
              </Link>
            ))}
          </section>
          <p className="analytics-scope-note">
            {metrics.retryEvents ? `${metrics.retryEvents} recorded retry events` : 'No retry events recorded'} · Only
            retained retry markers count; some providers omit them.
          </p>
        </>
      )}
    </>
  );
}
