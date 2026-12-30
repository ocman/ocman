import { Line } from 'react-chartjs-2';
import './dashboard/chartSetup';
import { SegmentedControl } from '../components/SegmentedControl';
import { REFERENCE_LINE_COLOR } from '../lib/chartConfig';
import { formatCount, formatExactDate } from '../lib/format';
import { burndownLayout, burndownState, evenUseLine, quotaPeriodStart, recentPaceLine, type BurndownState, type TimePoint } from '../lib/subscriptionBurndown';
import { nowMarker, subscriptionChartOptions, SUBSCRIPTION_AXIS_WIDTH, SUBSCRIPTION_PLOT_INSET } from '../lib/subscriptionChartOptions';
import type { SubscriptionHistoryGroup, SubscriptionHistorySeries } from '../lib/subscriptionHistorySeries';
import { ProviderUsageSource } from './ProviderUsageSource';
import { SubscriptionChartData } from './SubscriptionChartData';

export interface SubscriptionChartRange { days: number; min: number; now: number; sampleIntervalMs: number }
export type SubscriptionProjection = 'average' | 'recent';

const PROJECTION_OPTIONS = [
  { value: 'average', label: 'Average pace' },
  { value: 'recent', label: 'Recent pace' },
] as const;
const NOTES: Partial<Record<BurndownState['kind'], string>> = {
  unused: 'Not used yet',
  empty: 'Used up',
  early: 'Too early to project',
};

function BurndownStatus({ state, end, now }: { state: BurndownState; end: TimePoint | undefined; now: number }) {
  if (state.kind === 'missing') return null;
  const runsOut = end?.y === 0 && state.resetsAt !== undefined && end.x < state.resetsAt;
  const note = runsOut ? `At this pace, empty ${formatExactDate(end.x, now)}`
    : end ? 'On pace to last'
      : state.kind === 'stale' ? `Last reading ${formatExactDate(state.at, now)}`
        : 'end' in state ? 'Needs more readings to project' : NOTES[state.kind];
  return <div className="subscription-burndown-status">
    <strong>{Math.round(state.left)}% left</strong>
    {note && <span data-tone={runsOut || state.kind === 'empty' ? 'warning' : undefined}>{note}</span>}
    {state.resetsAt !== undefined && state.resetsAt > now && state.kind !== 'unused' && <span>Resets {formatExactDate(state.resetsAt, now)}</span>}
  </div>;
}

/** One block per short quota window; its opacity shows the highest usage. */
function WindowStrip({ series, color, min, max }: { series: SubscriptionHistorySeries; color: string; min: number; max: number }) {
  const used = series.periods.filter(period => period.peak > 0 && period.to >= min);
  const position = (at: number) => 100 * (at - min) / (max - min);
  const highest = Math.round(Math.max(0, ...used.map(period => period.peak)));
  return <div className="subscription-strip">
    <span className="subscription-strip-label">{series.label}</span>
    <div className="subscription-strip-track" role="img" aria-label={`${series.label}: ${formatCount(used.length, 'window')} used, highest ${highest}%`}
      style={{ marginLeft: SUBSCRIPTION_AXIS_WIDTH, marginRight: SUBSCRIPTION_PLOT_INSET }}>
      {used.map(period => {
        const from = Math.max(min, period.from, quotaPeriodStart(series.label, period.resetsAt) ?? 0);
        return <span key={period.from} title={`${formatExactDate(from)}: up to ${Math.round(period.peak)}% used`} style={{
          left: `${position(from)}%`,
          width: `${Math.max(0, position(period.to) - position(from))}%`,
          background: color,
          opacity: 0.2 + 0.8 * period.peak / 100,
        }} />;
      })}
    </div>
  </div>;
}

function BurndownPlot({ accountName, series, color, range, max, isOnly, projectionType }: {
  accountName: string;
  series: SubscriptionHistorySeries;
  color: string;
  range: SubscriptionChartRange;
  max: number;
  isOnly: boolean;
  projectionType: SubscriptionProjection;
}) {
  const { min, now, sampleIntervalMs } = range;
  const state = burndownState(series, now, sampleIntervalMs);
  const isRecent = projectionType === 'recent';
  const projection = isRecent ? recentPaceLine(series, state)
    : 'end' in state ? [{ x: state.at, y: state.left }, state.end] : [];
  const reference = { pointRadius: 0, borderWidth: 1.5, spanGaps: false };
  return <div className="subscription-burndown-plot">
    <div className="subscription-burndown-chart">
      <Line role="img" aria-label={`${accountName}${isOnly ? '' : ` ${series.label}`} subscription usage history`} data={{
        datasets: [
          {
            label: series.label, data: series.data.map(({ x, y }) => ({ x, y: y === null ? null : 100 - y })),
            borderColor: color, backgroundColor: `${color}24`, borderWidth: 2, fill: 'origin', pointRadius: 0, spanGaps: false,
          },
          { ...reference, label: 'Even use', data: evenUseLine(series.label, series.periods, min, max), borderColor: REFERENCE_LINE_COLOR, borderDash: [6, 4] },
          { ...reference, label: isRecent ? 'Recent-pace projection' : 'Average-pace projection', data: projection, borderColor: color, borderWidth: 2, borderDash: [2, 4] },
        ],
      }} options={subscriptionChartOptions(min, max, 'left')} plugins={[nowMarker(now)]} />
    </div>
    <div className="subscription-burndown-summary">
      <span className="subscription-burndown-quota">{series.label}</span>
      <BurndownStatus state={state} end={projection.at(-1)} now={now} />
    </div>
  </div>;
}

/** Quota left per account, with the pace that would use it up exactly at its reset. */
export function SubscriptionBurndown({ groups, colors, range, projectionType, onProjectionChange }: {
  groups: SubscriptionHistoryGroup[];
  colors: Map<string, string>;
  range: SubscriptionChartRange;
  projectionType: SubscriptionProjection;
  onProjectionChange: (value: SubscriptionProjection) => void;
}) {
  const { min, now } = range;
  const accounts = groups.map(group => ({ group, ...burndownLayout(group.series, min) }));
  // Every account shares one time axis. Look ahead to the last reset, but
  // never give the future more room than the readings.
  const lastReset = Math.max(now, ...accounts.flatMap(({ plots }) => plots.map(plot => plot.periods.at(-1)?.resetsAt ?? now)));
  const max = Math.min(lastReset, now + (now - min));
  return <div className="subscription-stack">
    <div className="subscription-projection-controls">
      <ul className="subscription-legend" aria-label="Line styles">
        <li><i className="subscription-key" />Quota left</li>
        <li><i className="subscription-key subscription-key--dashed" />Even use until reset</li>
        <li><i className="subscription-key subscription-key--dotted" />Projection</li>
      </ul>
      <SegmentedControl label="Projection type" options={PROJECTION_OPTIONS} value={projectionType} onChange={onProjectionChange} />
    </div>
    {accounts.map(({ group, plots, strips, unused }) => {
      const color = colors.get(group.id) ?? '';
      return <section key={group.id} className="subscription-card" aria-labelledby={`history-${group.id}`}>
        <header className="subscription-burndown-header">
          <h3 id={`history-${group.id}`}><i className="subscription-swatch" style={{ background: color }} aria-hidden="true" />{group.name}</h3>
          <ProviderUsageSource platformName={group.platformName} machineName={group.machineName} />
        </header>
        {plots.length + strips.length + unused.length === 0 && <p className="subscription-status">No readings in this period.</p>}
        {plots.map(series => <BurndownPlot key={series.key} accountName={group.name} series={series} color={color} range={range} max={max} isOnly={plots.length === 1} projectionType={projectionType} />)}
        {strips.map(series => <WindowStrip key={series.key} series={series} color={color} min={min} max={max} />)}
        {unused.length > 0 && <p className="subscription-status">Not used in this period: {unused.map(series => series.label).join(', ')}</p>}
        <SubscriptionChartData name={`${group.name} subscription usage history`} series={group.series} days={range.days} min={min} max={now} />
      </section>;
    })}
  </div>;
}
