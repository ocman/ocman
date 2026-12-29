import { useQuery } from '@tanstack/react-query';
import { Bar, Line } from 'react-chartjs-2';
import './chartSetup';
import { EmptyState } from '../../components/EmptyState';
import { InlineAlert } from '../../components/InlineAlert';
import { PageState } from '../../components/PageState';
import { BAR_OPTIONS_STACKED, LINE_OPTIONS_LINES_CHANGED, PR_STATE_COLORS } from '../../lib/chartConfig';
import { formatNumber, formatPercent } from '../../lib/format';
import { pullRequestsApi, type PullRequestStats, type PullRequestStatsDay } from '../../lib/pullRequestsApi';
import { AnalyticsFilters } from './AnalyticsFilters';
import { useAnalyticsView } from './analyticsView';
import { useDashboard } from './context';
import { ChartCard, ChartSkeletons, MetricCard } from './shared';

const states = [
  ['merged', 'Merged'],
  ['open', 'Open'],
  ['draft', 'Draft'],
  ['closed', 'Closed'],
] as const;

/** Filled to the zero line. A single day has no area, so it shows its point. */
const area = (label: string, data: number[], color: string) => ({
  label,
  data,
  borderColor: color,
  backgroundColor: `${color}80`,
  borderWidth: 2,
  fill: 'origin' as const,
  pointRadius: data.length === 1 ? 4 : 0,
  pointHoverRadius: 4,
  pointBackgroundColor: color,
});

const prs = (count: number) => `${formatNumber(count)} linked ${count === 1 ? 'PR' : 'PRs'}`;

export function PullRequestsTab() {
  const { dirScope } = useDashboard();
  const v = useAnalyticsView();
  const params = { range: v.range, dir: dirScope || undefined };
  const stats = useQuery({
    queryKey: ['pull-request-stats', params],
    queryFn: ({ signal }) => pullRequestsApi.stats(params, signal),
    refetchInterval: 60_000,
  });
  const { view, onDaysChange } = v.filters();
  const retry = () => void stats.refetch();
  return (
    <>
      {/* Links are not filtered by machine, so the filter bar must not say they are. */}
      <AnalyticsFilters view={{ ...view, machineId: undefined }} days={v.days} onDaysChange={onDaysChange} />
      {stats.isLoading && <ChartSkeletons labels={['Loading linked pull requests', 'Loading lines changed']} />}
      {stats.error && !stats.data && (
        <PageState error title="Pull request stats unavailable" description="Could not read the linked pull requests." onRetry={retry} />
      )}
      {stats.isRefetchError && stats.data && (
        <InlineAlert compact tone="warning" onRetry={retry} retrying={stats.isFetching}>
          Refresh failed. Showing the last loaded data.
        </InlineAlert>
      )}
      {stats.data && <PullRequestCharts stats={stats.data} />}
    </>
  );
}

function PullRequestCharts({ stats }: { stats: PullRequestStats }) {
  const { daily, undated, unsized, unavailableMachines } = stats;
  const sum = (key: Exclude<keyof PullRequestStatsDay, 'date'>) => daily.reduce((total, day) => total + day[key], 0);
  const linked = states.reduce((total, [key]) => total + sum(key), 0);
  const merged = sum('merged');
  const partial = unsized ? `Excludes ${prs(unsized)} of unknown size` : undefined;
  const labels = daily.map((day) => day.date);
  return (
    <>
      {unavailableMachines > 0 && (
        <InlineAlert compact tone="warning">
          {unavailableMachines === 1 ? 'One connected machine' : `${unavailableMachines} connected machines`} could not
          be read, so some linked PRs may be missing.
        </InlineAlert>
      )}
      <div className="metrics-summary-grid">
        <MetricCard label="Linked PRs" value={formatNumber(linked)} tone="blue" subvalue={`${formatNumber(sum('open') + sum('draft'))} still open`} />
        <MetricCard label="Merged" value={formatNumber(merged)} tone="purple" subvalue={linked ? `${formatPercent(merged / linked)} of linked PRs` : undefined} />
        <MetricCard label="Lines added" value={formatNumber(sum('additions'))} tone="green" subvalue={partial} />
        <MetricCard label="Lines removed" value={formatNumber(sum('deletions'))} tone="orange" subvalue={partial} />
      </div>
      <ChartCard
        title="Linked pull requests per day"
        caption={`PRs linked to a session, counted once and coloured by their current state. A PR older than its session counts on the day the session started, any other PR on the day it was created.${undated ? ` ${prs(undated)} not shown: creation date unknown.` : ''}`}
      >
        {linked === 0 ? (
          <EmptyState>No linked pull requests in this range.</EmptyState>
        ) : (
          <Bar
            data={{
              labels,
              datasets: states.map(([key, label]) => ({ label, data: daily.map((day) => day[key]), backgroundColor: PR_STATE_COLORS[key] })),
            }}
            options={BAR_OPTIONS_STACKED}
          />
        )}
      </ChartCard>
      <ChartCard
        title="Lines added and removed per day"
        caption={`Total size of the PRs counted that day, whatever their state, including changes made before the session.${unsized ? ` ${prs(unsized)} not included: size unknown.` : ''}`}
      >
        {linked === 0 ? (
          <EmptyState>No linked pull requests in this range.</EmptyState>
        ) : (
          <Line
            data={{
              labels,
              datasets: [
                area('Added', daily.map((day) => day.additions), PR_STATE_COLORS.open),
                area('Removed', daily.map((day) => -day.deletions), PR_STATE_COLORS.closed),
              ],
            }}
            options={LINE_OPTIONS_LINES_CHANGED}
          />
        )}
      </ChartCard>
    </>
  );
}
