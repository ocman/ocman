import './chartSetup';
import { Line } from 'react-chartjs-2';
import { EmptyState } from '../../components/EmptyState';
import { InlineAlert } from '../../components/InlineAlert';
import type { DatabaseSizeSample } from '../../lib/api';
import { CHART_COLORS, LINE_OPTIONS_DATABASE_SIZE } from '../../lib/chartConfig';
import { formatCount, formatNumber } from '../../lib/format';
import { useAnalyticsOverview, useDatabaseSizes } from '../../lib/queries';
import { ChartCard, ChartSkeleton, MetricCardsSkeleton } from './shared';
import { KpiStrip } from './KpiStrip';
import { useBetaFeatures } from '../../lib/betaFeatures';
import { ForegroundUsage } from './RunTimeCharts';

export function InstanceHealth() {
  return (
    <>
      <Inventory />
      <h3>Storage · last 90 days</h3>
      <Diagnostics />
      <ForegroundUsage />
    </>
  );
}

const formatDatabaseSizeTime = (timestamp: number) =>
  new Date(timestamp).toLocaleString('en-US', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });

function DatabaseSizeChart({ samples, isLoading }: { samples?: DatabaseSizeSample[]; isLoading: boolean }) {
  const timestamps = [...new Set(samples?.map((sample) => sample.sampledAt) ?? [])].sort((a, b) => a - b);
  const sizeByKey = new Map(
    samples?.map((sample) => [`${sample.database}:${sample.sampledAt}`, sample.sizeBytes / 1024 / 1024]) ?? [],
  );
  const labels = new Map(samples?.map((sample) => [sample.database, sample.label]) ?? []);
  const series = [...labels.keys()].sort((a, b) => labels.get(a)!.localeCompare(labels.get(b)!) || a.localeCompare(b));
  return (
    <>
      <div className="metrics-chart-grid">
        {isLoading && !samples ? (
          <ChartSkeleton label="Loading database sizes" />
        ) : (
          <ChartCard title="Database Size (log scale)">
            {timestamps.length ? (
              <Line
                data={{
                  labels: timestamps.map(formatDatabaseSizeTime),
                  datasets: series.map((name, index) => ({
                    label: `${labels.get(name)} (MiB)`,
                    data: timestamps.map((timestamp) => sizeByKey.get(`${name}:${timestamp}`) ?? null),
                    borderColor: CHART_COLORS[index % CHART_COLORS.length],
                    backgroundColor: `${CHART_COLORS[index % CHART_COLORS.length]}26`,
                    tension: 0.25,
                    pointRadius: 1,
                  })),
                }}
                options={LINE_OPTIONS_DATABASE_SIZE}
              />
            ) : (
              <EmptyState>No database size samples yet.</EmptyState>
            )}
          </ChartCard>
        )}
      </div>
      <div className="analytics-scope-note">Database sizes cover this local instance and are not project-scoped.</div>
    </>
  );
}

function Inventory() {
  const factoryEnabled = useBetaFeatures((s) => s.factory);
  const overviewQ = useAnalyticsOverview();
  const overview = overviewQ.data;
  const total = (counts: Record<string, number>) => Object.values(counts).reduce((sum, count) => sum + count, 0);
  const breakdown = (counts: Record<string, number>) =>
    Object.entries(counts)
      .map(([status, count]) => `${status}: ${count}`)
      .join(' / ');

  return (
    <div>
      <section aria-labelledby="inventory-heading">
        <h2 id="inventory-heading" className="analytics-section-heading">
          All-time inventory
        </h2>
        {overviewQ.error instanceof Error && <InlineAlert>{overviewQ.error.message}</InlineAlert>}
        {overviewQ.isLoading && !overview && (
          <MetricCardsSkeleton cards={factoryEnabled ? 7 : 4} label="Loading inventory" />
        )}
        {overview && (
          <>
            <div className="analytics-scope-note">
              Inventory totals are scoped to this {overview.inventoryScope} ocman instance.
            </div>
            <KpiStrip
              label="Inventory"
              items={[
                {
                  label: 'Sessions',
                  value: formatNumber(overview.totalSessions - overview.subagentSessions),
                  detail: `All time, incl. archived · excl. ${formatCount(overview.subagentSessions, 'subagent session')}`,
                },
                { label: 'Projects', value: formatNumber(overview.totalProjects) },
                { label: 'Routines', value: formatNumber(overview.totalRoutines) },
                {
                  label: 'Routine runs',
                  value: formatNumber(total(overview.routineRunsByStatus)),
                  detail: breakdown(overview.routineRunsByStatus) || undefined,
                },
                ...(factoryEnabled
                  ? [
                      {
                        label: 'Factory epics',
                        value: formatNumber(total(overview.factoryEpicsByStatus)),
                        detail: breakdown(overview.factoryEpicsByStatus) || undefined,
                      },
                      {
                        label: 'Factory issues',
                        value: formatNumber(total(overview.factoryIssuesByStatus)),
                        detail: breakdown(overview.factoryIssuesByStatus) || undefined,
                      },
                      {
                        label: 'Factory attempts',
                        value: formatNumber(total(overview.factoryAttemptsByPhase)),
                        detail: breakdown(overview.factoryAttemptsByTerminalOutcome) || undefined,
                      },
                    ]
                  : []),
              ]}
            />
          </>
        )}
      </section>
    </div>
  );
}

function Diagnostics() {
  const q = useDatabaseSizes({ days: 90 });
  if (q.error && !q.data)
    return <InlineAlert onRetry={() => void q.refetch()}>Storage unavailable. {q.error.message}</InlineAlert>;
  return (
    <>
      {q.error && (
        <InlineAlert tone="warning" onRetry={() => void q.refetch()}>
          {q.error.message}
        </InlineAlert>
      )}
      <DatabaseSizeChart samples={q.data} isLoading={q.isLoading} />
    </>
  );
}
