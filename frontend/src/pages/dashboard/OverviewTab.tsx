import { Outlook } from './Outlook';
import { Link, useNavigate } from 'react-router-dom';
import { Button, SelectField } from '../../components/Control';
import { useAnalyticsView, shift, download } from './analyticsView';
import { money, compareRows } from './spend';
import './chartSetup';
import { Line } from 'react-chartjs-2';
import { InlineAlert } from '../../components/InlineAlert';
import { LINE_INTERACTION, LINE_LEGEND_LABELS, CHART_COLORS, TIME_X } from '../../lib/chartConfig';
import { formatNumber } from '../../lib/format';
import { useActivity, useMetrics } from '../../lib/queries';
import { sessionStarts } from './sessionStarts';
import { SessionStartsChart, SessionsStat } from './SessionStartsChart';
import { AnalyticsFilters } from './AnalyticsFilters';

import { ChartCard, ChartSkeleton, MetricCardsSkeleton } from './shared';

const metrics = ['Effective cost', 'Requests', 'Tokens', 'P95 duration'];
const display = (n: number, i: number) =>
  i === 0 ? money(n) : i === 3 ? (n ? `${(n / 1000).toFixed(2)} s` : '—') : formatNumber(n);
export function OverviewTab() {
  const v = useAnalyticsView();
  const navigate = useNavigate();
  const today = v.filters().view.today;
  const end = v.range && v.range.to < today ? v.range.to : shift(today, -1);
  const start = shift(end, -6);
  const needLookback = !!v.range && v.range.from > start && v.params.get('forecast') !== 'off';
  const closed = useMetrics({ ...v.query, from: start, to: end }, { enabled: needLookback });
  const q = useMetrics({ ...v.query, group: 'model' });
  const previous = useMetrics({ ...v.query, ...v.previous, group: 'model' }, { enabled: !!v.previous });
  // No `days`: an elapsed 365×24h window can start inside a later day across
  // daylight saving, while the default calendar year only clips the first day.
  const activity = useActivity({ dir: v.query.dir, machineId: v.query.machineId });
  const started = sessionStarts(activity.data, v.range, v.days);
  const startedBefore = v.previous ? sessionStarts(activity.data, v.previous, v.days) : undefined;
  const m = q.data;
  const prior = v.previous ? previous.data : undefined;
  const selected = Math.max(0, metrics.indexOf(v.params.get('metric') ?? ''));
  const rows = compareRows(m?.breakdown ?? [], prior ? (prior.breakdown ?? []) : undefined).sort(
    (a, b) => Math.abs(b.change ?? b.effective) - Math.abs(a.change ?? a.effective),
  );
  const days = v.range
    ? Array.from({ length: v.days }, (_, i) => shift(v.range!.from, i))
    : (m?.series.map((p) => p.label) ?? []);
  const summary = (data: typeof m) =>
    data
      ? [data.summary.totalEffectiveCost, data.summary.requests, data.summary.totalTokens, data.summary.p95DurationMs]
      : [];
  function daily(data: typeof m, start?: string) {
    const values = new Map(
      data?.series.map((p, i) => [
        p.label,
        [
          p.cumulativeEffectiveCost - (data?.series[i - 1]?.cumulativeEffectiveCost ?? 0),
          p.count,
          p.inputTokens + p.outputTokens,
          p.p95DurationMs / 1000,
        ][selected],
      ]),
    );
    return days.map((date, i) => {
      const n = values.get(start ? shift(start, i) : date);
      return selected === 3 ? n || null : (n ?? 0);
    });
  }
  const current = daily(m);
  const rank = [0, 3, 6, 10].find((n) => String(n) === v.params.get('rank')) ?? 6;
  const recorded = new Map(
    m?.series.map((p, i) => [p.label, p.cumulativeEffectiveCost - (m?.series[i - 1]?.cumulativeEffectiveCost ?? 0)]),
  );
  const outlookDays = needLookback ? Array.from({ length: 7 }, (_, i) => shift(start, i)) : days;
  if (needLookback) {
    recorded.clear();
    closed.data?.series.forEach((point, i, series) =>
      recorded.set(point.label, point.cumulativeEffectiveCost - (series[i - 1]?.cumulativeEffectiveCost ?? 0)),
    );
  }
  const drill = (date: string) => navigate(v.link('models', { from: date, to: date, group: 'model' }));
  return (
    <>
      <AnalyticsFilters {...v.filters(m)} compare />
      {q.error && <InlineAlert onRetry={() => void q.refetch()}>{q.error.message}</InlineAlert>}
      {v.previous && previous.error && <InlineAlert>Comparison unavailable</InlineAlert>}
      {q.isLoading && (
        <>
          <MetricCardsSkeleton cards={5} label="Loading request summary" />
          <ChartSkeleton label="Loading daily activity" />
        </>
      )}
      {!q.isLoading && (
        <div className="an-kpis">
          {m &&
            summary(m).map((value, i) => {
              const before = summary(prior)[i];
              return (
                <Button key={i} aria-pressed={selected === i} onClick={() => v.update({ metric: metrics[i] })}>
                  <span>{metrics[i]}</span>
                  <strong>{display(value, i)}</strong>
                  {prior && <small>
                    {before == null || (i === 3 && !value)
                      ? '—'
                      : before
                        ? `${value > before ? '+' : ''}${((value / before - 1) * 100).toFixed(1)}%`
                        : i === 3
                          ? '—'
                          : value
                            ? 'New'
                            : 'No change'}
                  </small>}
                </Button>
              );
            })}
          <SessionsStat started={started} before={startedBefore} ranged={!!v.range} compare={!!v.previous} />
        </div>
      )}
      {m && (
        <>
          {m.summary.requests === 0 && <p>No requests in this selection.</p>}
          <ChartCard title={`Daily ${metrics[selected].toLowerCase()}${selected === 3 ? ' (seconds)' : ''}`}
            actions={
              <div className="an-actions">
                <SelectField aria-label="Inspect day" value="" onChange={(e) => drill(e.target.value)}>
                  <option disabled value="">
                    Inspect day…
                  </option>
                  {prior &&
                    v.previous &&
                    days.map((_, i) => {
                      const date = shift(v.previous!.from, i);
                      return (
                        <option value={date} key={date}>
                          Previous · {date}
                        </option>
                      );
                    })}
                  {days.map((date) => (
                    <option key={date}>{date}</option>
                  ))}
                </SelectField>
                <Button
                  size="small"
                  onClick={() => download(days.map((date, i) => ({ date, [metrics[selected]]: current[i] })))}
                >
                  Export CSV
                </Button>
              </div>
            }
          >
            <Line
              data={{
                labels: days,
                datasets: [
                  {
                    label: 'Current',
                    data: current,
                    borderColor: CHART_COLORS[0],
                    backgroundColor: CHART_COLORS[0],
                    pointRadius: 2,
                  },
                  ...(prior
                    ? [
                        {
                          label: `Previous · ${v.previous?.from} – ${v.previous?.to}`,
                          data: daily(prior, v.previous?.from),
                          borderColor: CHART_COLORS[2],
                          borderDash: [5, 4],
                          pointRadius: 0,
                        },
                      ]
                    : []),
                ],
              }}
              options={{
                maintainAspectRatio: false,
                interaction: { ...LINE_INTERACTION, axis: 'xy' },
                plugins: { legend: { labels: LINE_LEGEND_LABELS } },
                scales: { x: TIME_X, y: { beginAtZero: true } },
                onClick: (_, items) => {
                  if (items.length !== 1) return;
                  const { index, datasetIndex } = items[0];
                  drill(datasetIndex === 1 && v.previous ? shift(v.previous.from, index) : days[index]);
                },
              }}
            />
          </ChartCard>
        </>
      )}
      <SessionStartsChart query={activity} started={started} ranged={!!v.range} />
      {m && (
        <>
          {needLookback && closed.error && (
            <InlineAlert
              compact
              tone={closed.data ? 'warning' : 'error'}
              onRetry={() => void closed.refetch()}
              retrying={closed.isFetching}
            >
              {closed.data ? 'Forecast refresh failed. Showing the last loaded data.' : 'Forecast unavailable.'}
            </InlineAlert>
          )}
          {needLookback && closed.isLoading && <span role="status">Loading forecast…</span>}
          <Outlook
            forecastReady={!needLookback || !!closed.data}
            days={outlookDays}
            costs={outlookDays.map((day) => recorded.get(day) ?? null)}
            total={m.summary.totalEffectiveCost}
          />
          {rank > 0 && rows.length > 0 && <section className="an-ranking">
            <h3>{prior ? 'Largest cost changes' : 'Top spend'} · by model</h3>
            {rows.slice(0, rank).map((row) => (
              <Link className="an-rank" key={row.name} to={v.link('models', { model: row.name, group: 'model' })}>
                <span>{row.name || 'Unknown'}</span>
                <strong>{money(row.effective)}</strong>
                {row.change != null && (
                  <span>
                    {row.change > 0 ? '+' : ''}
                    {money(row.change)}
                  </span>
                )}{' '}
                →
              </Link>
            ))}
          </section>}
        </>
      )}
    </>
  );
}
