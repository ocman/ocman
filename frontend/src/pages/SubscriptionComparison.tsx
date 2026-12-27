import { Line } from 'react-chartjs-2';
import './dashboard/chartSetup';
import { comparisonPanels } from '../lib/subscriptionBurndown';
import { subscriptionChartOptions } from '../lib/subscriptionChartOptions';
import type { SubscriptionHistoryGroup } from '../lib/subscriptionHistorySeries';
import type { SubscriptionChartRange } from './SubscriptionBurndown';
import { SubscriptionChartData } from './SubscriptionChartData';

// Lines of one account share its color, so several budgets differ by dash.
const DASHES = [[], [6, 3], [2, 3], [10, 3, 2, 3]];
const dash = (line: number) => DASHES[line % DASHES.length];

/** One graph per quota window, with a line for every account that has it. */
export function SubscriptionComparison({ groups, colors, range }: {
  groups: SubscriptionHistoryGroup[];
  colors: Map<string, string>;
  range: SubscriptionChartRange;
}) {
  const { days, min, now } = range;
  const { panels, unused } = comparisonPanels(groups, min);
  return <div className="subscription-stack">
    {panels.map(({ title, lines }) => {
      const name = `${title} usage by account`;
      return <section key={title} className="subscription-card" aria-label={title}>
        <header className="subscription-comparison-header">
          <h3>{title}</h3>
          <ul className="subscription-legend" aria-label={`${title} accounts`}>
            {lines.map(line => <li key={line.key}>
              <svg width="22" height="12" aria-hidden="true">
                <line x1="0" x2="22" y1="6" y2="6" stroke={colors.get(line.accountId)} strokeWidth="3" strokeDasharray={dash(line.accountLine).join(' ') || undefined} />
              </svg>
              {line.label}<strong>{line.latest === null ? 'No reading' : `${Math.round(line.latest)}% used`}</strong>
            </li>)}
          </ul>
        </header>
        <div className="subscription-comparison-chart">
          <Line role="img" aria-label={name} data={{
            datasets: lines.map(line => ({
              label: line.label, data: line.data, borderColor: colors.get(line.accountId), borderDash: dash(line.accountLine), borderWidth: 2, pointRadius: 0, spanGaps: false,
            })),
          }} options={subscriptionChartOptions(min, now, 'used')} />
        </div>
        <SubscriptionChartData name={name} seriesHeading="Account" series={lines} days={days} min={min} max={now} />
      </section>;
    })}
    {panels.length + unused.length === 0 && <p className="subscription-status">No readings in this period.</p>}
    {unused.length > 0 && <p className="subscription-status">Not used in this period: {unused.join(', ')}</p>}
  </div>;
}
