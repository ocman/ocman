import { Bar } from 'react-chartjs-2';
import './chartSetup';
import type { PermissionStats } from '../../lib/api';
import { BAR_OPTIONS_STACKED, CHART_COLORS } from '../../lib/chartConfig';
import { formatNumber, formatPercent, formatSeconds } from '../../lib/format';
import { ChartCard, MetricCard } from './shared';

const evaluationDatasets = [
  ['safe', 'Safe'],
  ['unsafe', 'Unsafe'],
  ['cache-safe', 'Cache-safe'],
  ['denylisted', 'Denylisted'],
  ['error', 'Error'],
] as const;

export function PermissionStatsSection({ stats }: { stats: PermissionStats }) {
  return (
    <>
      <div className="metrics-summary-grid">
        <MetricCard label="Interruptions" value={formatNumber(stats.userDecisionCount)} tone="orange" subvalue="Recorded user decisions" />
        <MetricCard label="Affected sessions" value={formatNumber(stats.affectedSessions)} tone="blue" />
        <MetricCard label="Auto-approved rate" value={formatPercent(stats.autoApprovedRate)} tone="green" />
        <MetricCard label="Observed user wait" value={formatSeconds(stats.observedUserWaitMs / 1000)} tone="purple" subvalue="completed waits only" />
      </div>
      <div className="analytics-chart-pair">
        <ChartCard title="Permission approvals per day">
          <Bar
            data={{
              labels: stats.daily.map((day) => day.date),
              datasets: [
                ...evaluationDatasets.map(([key, label], index) => ({
                  label,
                  data: stats.daily.map((day) => day.evaluationResults[key] ?? 0),
                  backgroundColor: CHART_COLORS[index],
                  stack: 'permissions',
                })),
                {
                  label: 'Manual preemptions',
                  data: stats.daily.map((day) => day.manualPreemptions),
                  backgroundColor: CHART_COLORS[5],
                  stack: 'preemptions',
                },
              ],
            }}
            options={BAR_OPTIONS_STACKED}
          />
        </ChartCard>
        <ChartCard title="Observed user wait per day">
          <Bar data={{ labels: stats.daily.map((day) => day.date), datasets: [{ label: 'Wait (minutes)', data: stats.daily.map((day) => day.observedUserWaitMs / 60_000), backgroundColor: CHART_COLORS[3] }] }} options={BAR_OPTIONS_STACKED} />
        </ChartCard>
      </div>
      <h3>Decisions and preemptions</h3>
      <div className="metrics-summary-grid">
        <MetricCard label="Eligible requests" value={formatNumber(stats.eligibleRequests)} tone="blue" />
        <MetricCard label="Manual approval / denial" value={stats.userDenied != null && stats.userDecisionCount ? `${formatPercent(1-stats.userDenied/stats.userDecisionCount)} / ${formatPercent(stats.userDenied/stats.userDecisionCount)}` : '—'} tone="blue" />
        <MetricCard label="User decision rate" value={formatPercent(stats.userDecisionRate)} tone="orange" subvalue={`${formatNumber(stats.userDecisionCount)} decisions`} />
        <MetricCard label="Repeat requests" value={stats.repeatRequests == null ? '—' : formatNumber(stats.repeatRequests)} tone="purple" subvalue="After the first per session" />
        <MetricCard label="Manual preemptions" value={formatNumber(stats.manualPreemptions)} tone="orange" />
        <MetricCard label="Preemption rate" value={formatPercent(stats.manualPreemptionRate)} tone="orange" />
      </div>
      <h3>Timing and unresolved requests</h3>
      <div className="metrics-summary-grid">
        <MetricCard label="Median judgment time" value={formatSeconds(stats.medianJudgmentDurationMs / 1000)} tone="purple" />
        <MetricCard label="Median manual response time" value={formatSeconds(stats.medianManualResponseDurationMs / 1000)} tone="purple" />
        <MetricCard label="P95 user wait" value={formatSeconds(stats.p95UserWaitMs / 1000)} tone="purple" />
        <MetricCard label="Unresolved requests" value={formatNumber(stats.unresolvedEligibleRequests)} tone="orange" subvalue="excluded from wait time" />
      </div>
    </>
  );
}
