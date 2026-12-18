import './chartSetup';
import { Bar } from 'react-chartjs-2';
import { EmptyState } from '../../components/EmptyState';
import { InlineAlert } from '../../components/InlineAlert';
import type { ActivityDay } from '../../lib/api';
import { BAR_OPTIONS_SESSIONS, CHART_COLORS } from '../../lib/chartConfig';
import { formatNumber } from '../../lib/format';
import { ChartCard, ChartSlot } from './shared';
import { coverageNote, totalChange, type SessionStarts } from './sessionStarts';

type ActivityQuery = {
  data?: ActivityDay[];
  error: Error | null;
  isLoading: boolean;
  isFetching: boolean;
  refetch: () => unknown;
};

/** Read-only KPI card beside the selectable request metrics. */
export function SessionsStat({ started, before, ranged, compare }: {
  started?: SessionStarts;
  before?: SessionStarts;
  ranged: boolean;
  compare: boolean;
}) {
  const known = started && (!ranged || started.covered > 0);
  const note = started && coverageNote(started, ranged);
  const change = started?.complete && before?.complete ? totalChange(started.total, before.total) : '—';
  return (
    <div className="an-kpi">
      <span>Sessions</span>
      <strong>{known ? formatNumber(started.total) : '—'}</strong>
      {(note || compare) && <small>{note ?? change}</small>}
    </div>
  );
}

export function SessionStartsChart({ query, started, ranged }: { query: ActivityQuery; started?: SessionStarts; ranged: boolean }) {
  return (
    <>
      {query.error && (
        <InlineAlert
          compact
          tone={query.data ? 'warning' : 'error'}
          onRetry={() => void query.refetch()}
          retrying={query.isFetching}
        >
          {query.data ? 'Session refresh failed. Showing the last loaded data.' : 'Session counts unavailable.'}
        </InlineAlert>
      )}
      <ChartSlot isLoading={query.isLoading} label="Loading sessions started">
        {started && (
          <ChartCard
            title="Sessions started per day"
            caption={[
              'Main sessions by start day, excluding subagents. Agent and model filters do not apply; daily counts cover up to one year of retained history.',
              ranged && started.covered > 0 && !started.complete ? `This range is retained from ${started.labels[0]}.` : '',
            ].filter(Boolean).join(' ')}
          >
            {ranged && started.covered === 0 ? (
              <EmptyState>No retained session history for this range.</EmptyState>
            ) : (
              <Bar
                data={{
                  labels: started.labels,
                  datasets: [{ label: 'Sessions', data: started.counts, backgroundColor: CHART_COLORS[0] }],
                }}
                options={{ ...BAR_OPTIONS_SESSIONS, plugins: { legend: { display: false } } }}
              />
            )}
          </ChartCard>
        )}
      </ChartSlot>
    </>
  );
}
