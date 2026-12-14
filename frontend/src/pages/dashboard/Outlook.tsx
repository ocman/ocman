import { Link } from 'react-router-dom';
import { CheckboxField, SelectField, TextField } from '../../components/Control';
import { useAnalyticsView } from './analyticsView';
import { money, outlook } from './spend';

export function Outlook({
  days,
  costs,
  total,
  forecastReady,
}: {
  forecastReady: boolean;
  days: string[];
  costs: (number | null)[];
  total: number;
}) {
  const v = useAnalyticsView();
  const { projection, spikes } = outlook(days, costs, v.filters().view.today);
  const budget = Number(v.params.get('budget'));
  const limit = Number.isFinite(budget) && budget > 0 ? budget : null;
  const enabled = v.params.get('forecast') !== 'off';
  const alerts = v.params.get('alerts') !== 'off';
  return (
    <div className="an-outlook">
      <details className="an-note">
        <summary>Customize dashboard</summary>
        <div className="an-actions">
          <label>
            Budget for this view (USD){' '}
            <TextField
              type="number"
              min="0"
              step="0.01"
              value={v.params.get('budget') ?? ''}
              onChange={(e) => v.update({ budget: e.target.value }, true)}
            />
          </label>
          <label>
            <CheckboxField
              checked={enabled}
              onChange={(e) => v.update({ forecast: e.target.checked ? undefined : 'off' })}
            />{' '}
            Forecast
          </label>
          <label>
            <CheckboxField
              checked={alerts}
              onChange={(e) => v.update({ alerts: e.target.checked ? undefined : 'off' })}
            />{' '}
            Spend spikes
          </label>
          <label>
            Contributors{' '}
            <SelectField value={v.params.get('rank') ?? '6'} onChange={(e) => v.update({ rank: e.target.value })}>
              {[0, 3, 6, 10].map((n) => (
                <option key={n}>{n}</option>
              ))}
            </SelectField>
          </label>
        </div>
        <p>
          Copy the link to save this configuration. Budget applies to the selected filters and period. The forecast
          repeats the last seven complete days of recorded spend. Spikes exceed the preceding week’s daily average by
          both 25% and two standard deviations.
        </p>
      </details>
      <div className="an-actions">
        {limit && (
          <strong>
            {money(limit)} budget · {money(Math.abs(limit - total))} {total > limit ? 'over' : 'left'}
          </strong>
        )}
        {enabled && forecastReady && (
          <span>7-day forecast · {projection == null ? 'Needs 7 complete days' : money(projection)}</span>
        )}
        {alerts &&
          spikes.slice(-5).map((date) => (
            <Link key={date} to={v.link('models', { from: date, to: date, group: 'model' })}>
              Spend spike · {date} →
            </Link>
          ))}
      </div>
    </div>
  );
}
