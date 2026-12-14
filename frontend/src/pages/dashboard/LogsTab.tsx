import { useState } from 'react';
import { api } from '../../lib/api';
import { Link, Navigate } from 'react-router-dom';
import { Button, SearchField } from '../../components/Control';
import { DataTable } from '../../components/DataTable';
import type { RequestMetricsRow } from '../../lib/api';
import { formatExactDate } from '../../lib/format';
import { download, resetPage, useAnalyticsView } from './analyticsView';
import { money } from './spend';
import './LogsTab.css';
import { useMetricLogs } from '../../lib/queries';
import { Tabs, TabsList, TabsTrigger, TabsContent } from '../../components/Tabs';
import { InlineAlert } from '../../components/InlineAlert';
import { LoadingState } from '../../components/LoadingState';
import { PageState } from '../../components/PageState';
import { AnalyticsFilters } from './AnalyticsFilters';
import { MetricsPagination } from './shared';
import { LogRange, ProjectLogTable, SessionLogTable } from './StatsLogTables';

const PAGE_SIZE = 20;
const kinds = ['project', 'session', 'request'] as const;

export function LogsTab() {
  const v = useAnalyticsView();
  const { params } = v;
  const selectedLog = params.get('log');
  const kind = kinds.find((value) => value === selectedLog) ?? 'project';
  const page = Math.max(0, Number.parseInt(params.get('page') ?? '0', 10) || 0);
  const search = params.get('search') ?? '';
  const focused = kind === 'request' && params.get('focus') === '1' && params.get('request') && params.get('sid');
  const requestFilters =
    kind === 'request'
      ? {
          exactDir: params.get('exactDir') || undefined,
          requestId: focused ? params.get('request')! : undefined,
          sessionId: focused ? params.get('sid')! : undefined,
        }
      : {};
  const [exporting, setExporting] = useState(false);
  const [failure, setFailure] = useState(false);
  const exportAll = async () => {
    setExporting(true);
    setFailure(false);
    try {
      const all = await api.metricLogs({
        ...v.query,
        ...requestFilters,
        kind,
        search: kind === 'request' ? search : undefined,
        limit: -1,
        sessionLimit: -1,
        projectLimit: -1,
      });
      const rows = all[`${kind}s`] ?? [];
      if (rows.length !== all.total) throw new Error('Incomplete export');
      download(rows);
    } catch {
      setFailure(true);
    } finally {
      setExporting(false);
    }
  };
  const logsQ = useMetricLogs({
    kind,
    ...v.query,
    ...requestFilters,
    search: kind === 'request' ? search || undefined : undefined,
    limit: kind === 'request' ? PAGE_SIZE : undefined,
    offset: kind === 'request' ? page * PAGE_SIZE : undefined,
    sessionLimit: kind === 'session' ? PAGE_SIZE : undefined,
    sessionOffset: kind === 'session' ? page * PAGE_SIZE : undefined,
    projectLimit: kind === 'project' ? PAGE_SIZE : undefined,
    projectOffset: kind === 'project' ? page * PAGE_SIZE : undefined,
  });
  const logs = logsQ.data;
  const error = logsQ.error;
  if (
    logs &&
    !error &&
    !logsQ.isFetching &&
    !logsQ.isPlaceholderData &&
    page > Math.max(0, Math.ceil(logs.total / PAGE_SIZE) - 1)
  ) {
    const corrected = new URLSearchParams(params);
    const last = Math.ceil(logs.total / PAGE_SIZE) - 1;
    if (last > 0) corrected.set('page', String(last));
    else corrected.delete('page');
    return <Navigate replace to={{ search: `?${corrected}` }} />;
  }
  const retry = () => {
    void logsQ.refetch();
  };
  const changeLog = (value: string) => v.filter({ log: value === 'project' ? undefined : value });
  return (
    <>
      <AnalyticsFilters {...v.filters(logs)} />
      <Tabs className="chart-card" value={kind} onValueChange={changeLog}>
        <div className="metrics-log-header">
          <TabsList aria-label="Log views" className="metrics-log-tabs">
            {kinds.map((value) => (
              <TabsTrigger key={value} value={value}>
                {value[0].toUpperCase() + value.slice(1)} Log
              </TabsTrigger>
            ))}
          </TabsList>
          {logs && (
            <span className="metrics-log-range">
              <LogRange page={page} pageSize={PAGE_SIZE} total={logs.total} />
            </span>
          )}
        </div>
        <div className="an-actions">
          {kind === 'request' && (
            <SearchField
              aria-label="Search requests"
              placeholder="Request ID, title, model, agent or stop reason"
              value={search}
              onChange={(e) => v.update({ ...resetPage, search: e.target.value }, true)}
            />
          )}
          {focused && (
            <Button size="small" onClick={() => v.filter({})}>
              All requests
            </Button>
          )}
          {requestFilters.exactDir && (
            <Button size="small" onClick={() => v.filter({ exactDir: undefined })}>
              Include subdirectories
            </Button>
          )}
          {logs && (
            <Button size="small" disabled={exporting || !logs.total} onClick={exportAll}>
              {exporting ? 'Exporting…' : 'Export all CSV'}
            </Button>
          )}
        </div>
        {failure && <InlineAlert onRetry={exportAll}>Export failed. Try again.</InlineAlert>}
        {kinds.map((value) => (
          <TabsContent key={value} value={value}>
            {error &&
              (logs ? (
                <InlineAlert tone="warning" compact onRetry={retry} retrying={logsQ.isFetching}>
                  Could not refresh logs. Showing the last loaded results. {error.message}
                </InlineAlert>
              ) : (
                <PageState
                  error
                  compact
                  title="Logs unavailable"
                  description={error.message}
                  onRetry={retry}
                  retrying={logsQ.isFetching}
                />
              ))}
            {logsQ.isLoading && !logs && <LoadingState>Loading logs...</LoadingState>}
            {logs && value === 'project' && (
              <ProjectLogTable projects={logs.projects ?? []} pageOffset={page * PAGE_SIZE} />
            )}
            {logs && value === 'session' && (
              <SessionLogTable sessions={logs.sessions ?? []} pageOffset={page * PAGE_SIZE} />
            )}
            {logs && value === 'request' && <RequestSplit rows={logs.requests ?? []} />}
            {logs && (
              <MetricsPagination
                page={page}
                pageSize={PAGE_SIZE}
                total={logs.total}
                onChange={(page) => v.filter({ page })}
              />
            )}
          </TabsContent>
        ))}
      </Tabs>
    </>
  );
}
function RequestSplit({ rows }: { rows: RequestMetricsRow[] }) {
  const v = useAnalyticsView();
  const selected = rows.find((r) => r.id === v.params.get('request') && r.sessionId === v.params.get('sid'));
  if (!rows.length)
    return (
      <p>
        No matching requests.{' '}
        <Button size="small" onClick={() => v.filter({ search: '', agent: '', model: '', dir: '' })}>
          Clear filters
        </Button>
      </p>
    );
  const choose = (r: RequestMetricsRow) => v.update({ request: r.id, sid: r.sessionId });
  return (
    <div className="an-split">
      <DataTable framed>
        <tbody>
          {rows.map((r) => (
            <tr
              key={JSON.stringify([r.sessionId, r.id])}
              aria-selected={r === selected}
              onClick={(e) => {
                if (!(e.target as HTMLElement).closest('button,a') && !window.getSelection()?.toString()) choose(r);
              }}
            >
              <td>
                <Button size="compact" variant="link" onClick={() => choose(r)}>
                  {r.model}
                </Button>
                <div>
                  {formatExactDate(r.timeCreated)} · {r.agent}
                </div>
              </td>
              <td>
                <span>{r.stopReason}</span>
                <div>{money(r.effectiveCost)}</div>
              </td>
            </tr>
          ))}
        </tbody>
      </DataTable>
      <aside>
        {selected ? (
          <RequestDetail row={selected} />
        ) : v.params.has('request') ? (
          'Selected request is not on this page.'
        ) : (
          'Select a request to inspect its session, tokens and cost.'
        )}
      </aside>
    </div>
  );
}
function RequestDetail({ row: r }: { row: RequestMetricsRow }) {
  const source = r.cost > 0 ? 'Reported' : r.calcCost > 0 ? 'Estimated' : 'Unavailable';
  return (
    <>
      <h3>Request details</h3>
      <Link to={`/session/${encodeURIComponent(r.sessionId)}`}>Open originating session →</Link>
      <dl>
        {Object.entries({
          Request: r.id,
          Session: r.sessionId,
          Created: formatExactDate(r.timeCreated),
          Model: r.model,
          Agent: r.agent,
          Stop: r.stopReason,
          Duration: r.durationMs ? `${r.durationMs} ms` : null,
          'Tokens/s': r.tokensPerSecond || null,
          Input: r.inputTokens,
          Output: r.outputTokens,
          'Cache read': r.cacheReadTokens,
          'Cache write': r.cacheWriteTokens,
          'Cost source': source,
          Effective: r.effectiveCost ? money(r.effectiveCost) : null,
          Reported: r.cost ? money(r.cost) : null,
          Estimated: r.calcCost ? money(r.calcCost) : null,
        }).map(([label, value]) => (
          <div key={label}>
            <dt>{label}</dt>
            <dd>{value ?? '—'}</dd>
          </div>
        ))}
      </dl>
    </>
  );
}
