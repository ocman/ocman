import { Line } from 'react-chartjs-2';
import './dashboard/chartSetup';
import { comparisonPanels } from '../lib/subscriptionBurndown';
import { subscriptionChartOptions } from '../lib/subscriptionChartOptions';
import type { SubscriptionHistoryGroup } from '../lib/subscriptionHistorySeries';
import type { SubscriptionChartRange } from './SubscriptionBurndown';
import { SubscriptionChartData } from './SubscriptionChartData';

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
              <i className="subscription-swatch" style={{ background: colors.get(line.accountId) }} aria-hidden="true" />
              {line.label}<strong>{line.latest === null ? 'No reading' : `${Math.round(line.latest)}% used`}</strong>
            </li>)}
          </ul>
        </header>
        <div className="subscription-comparison-chart">
          <Line role="img" aria-label={name} data={{
            datasets: lines.map(line => ({
              label: line.label, data: line.data, borderColor: colors.get(line.accountId), borderWidth: 2, pointRadius: 0, spanGaps: false,
            })),
          }} options={subscriptionChartOptions(min, now, 'used')} />
        </div>
        <SubscriptionChartData name={name} seriesHeading="Account" series={lines} days={days} min={min} max={now} />
      </section>;
    })}
    {panels.length === 0 && <p className="subscription-status">No readings in this period.</p>}
    {unused.length > 0 && <p className="subscription-status">Not used in this period: {unused.join(', ')}</p>}
  </div>;
}
