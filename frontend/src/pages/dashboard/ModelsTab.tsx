import './chartSetup';
import { Bar } from 'react-chartjs-2';
import { Link } from 'react-router-dom';
import { Button, SelectField } from '../../components/Control';
import { DataTable } from '../../components/DataTable';
import { InlineAlert } from '../../components/InlineAlert';
import { money, compareRows } from './spend';
import { BAR_OPTIONS_STACKED, CHART_COLORS } from '../../lib/chartConfig';
import { formatNumber, formatPercent } from '../../lib/format';
import { useMetrics } from '../../lib/queries';
import { AnalyticsFilters } from './AnalyticsFilters';
import { download, useAnalyticsView } from './analyticsView';
import { ChartCard, ChartSkeleton } from './shared';

const columns = {
  name: 'Group',
  effective: 'Effective',
  share: 'Share',
  change: 'Δ USD',
  requests: 'Requests',
  tokens: 'Tokens',
  unit: '$/req',
  perMillion: '$/1M',
  reported: 'Reported',
  estimated: 'Est. fallback',
  savings: 'Cache savings',
};
const keys = Object.keys(columns) as (keyof typeof columns)[];
export function ModelsTab() {
  const v = useAnalyticsView();
  const group = ['provider', 'agent', 'project', 'machine'].find((x) => v.params.get('group') === x) ?? 'model';
  const q = useMetrics({ ...v.query, group });
  const prev = useMetrics({ ...v.query, ...v.previous, group }, { enabled: !!v.previous });
  const points = q.data?.breakdown ?? [];
  const rows = compareRows(points, v.previous && prev.data ? (prev.data.breakdown ?? []) : undefined);
  const key = keys.find((k) => k === v.params.get('sort')) ?? 'effective';
  const asc = v.params.get('asc') === '1';
  rows.sort(
    (a, b) =>
      (asc ? 1 : -1) * (key === 'name' ? a.name.localeCompare(b.name) : (a[key] ?? -Infinity) - (b[key] ?? -Infinity)),
  );
  const labels = [...new Set(points.map((p) => p.date))];
  const current = new Set(points.map((p) => p.name)); // a side question costs money without a request
  const costs = new Map(points.map((p) => [JSON.stringify([p.name, p.date]), p.effective]));
  return (
    <>
      <AnalyticsFilters {...v.filters(q.data)} compare />
      <div className="an-heading">
        <h3>Effective cost</h3>
        <div className="an-actions">
          <span>Group by</span>
          <SelectField aria-label="Group by" value={group} onChange={(e) => v.update({ group: e.target.value })}>
            {['model', 'provider', 'project', 'agent', 'machine'].map((g) => (
              <option key={g} value={g}>
                {g[0].toUpperCase() + g.slice(1)}
              </option>
            ))}
          </SelectField>
          <Button size="small" onClick={() => download(rows)} disabled={!rows.length}>
            Export CSV
          </Button>
        </div>
      </div>
      {q.error && <InlineAlert onRetry={() => void q.refetch()}>{q.error.message}</InlineAlert>}
      {v.previous && prev.error && <InlineAlert>Comparison unavailable</InlineAlert>}
      {q.isLoading && <ChartSkeleton label="Loading costs" />}
      {q.data && (
        <>
          {labels.length > 0 && (
            <ChartCard
              title="Daily effective cost · USD"
              caption="Effective cost uses positive reported costs and estimates other requests when prices are available."
            >
              <Bar
                data={{
                  labels,
                  datasets: rows
                    .filter((r) => current.has(r.name))
                    .map(({ name }, i) => ({
                      label: name || 'Unknown',
                      backgroundColor: CHART_COLORS[i % CHART_COLORS.length],
                      data: labels.map((date) => costs.get(JSON.stringify([name, date])) ?? 0),
                    })),
                }}
                options={BAR_OPTIONS_STACKED}
              />
            </ChartCard>
          )}
          <h3>Cost by {group}</h3>
          <DataTable framed className="an-cost">
            <thead>
              <tr>
                {keys.map((k) => (
                  <th key={k} aria-sort={key === k ? (asc ? 'ascending' : 'descending') : undefined}>
                    <Button
                      variant="ghost"
                      size="compact"
                      onClick={() => v.update({ sort: k, asc: k === key && !asc ? 1 : undefined })}
                    >
                      {columns[k]}
                      {key === k ? (asc ? ' ↑' : ' ↓') : ''}
                    </Button>
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <tr key={row.name}>
                  {keys.map((k) => {
                    const n = row[k];
                    return (
                      <td key={k}>
                        {typeof n === 'string' ? (
                          group === 'provider' || !n ? (
                            n || 'Unknown'
                          ) : (
                            <Link
                              to={v.link('logs', {
                                log: 'request',
                                [group === 'project' ? 'dir' : group === 'machine' ? 'machineId' : group]: n,
                                exactDir: group === 'project' ? n : undefined,
                                search: undefined,
                              })}
                            >
                              {n}
                            </Link>
                          )
                        ) : n == null ? (
                          '—'
                        ) : k === 'share' ? (
                          formatPercent(n)
                        ) : k === 'requests' || k === 'tokens' ? (
                          formatNumber(n)
                        ) : (
                          money(n)
                        )}
                      </td>
                    );
                  })}
                </tr>
              ))}
            </tbody>
          </DataTable>
          {!rows.length && <p>No spend breakdown for this selection.</p>}
          <details className="an-note">
            <summary>How costs are calculated</summary>
            <p>Cache savings compare reads with standard input prices. Token counts exclude cache. Projects follow session directories.</p>
          </details>
        </>
      )}
    </>
  );
}
