import './chartSetup';
import { Bar } from 'react-chartjs-2';
import { InlineAlert } from '../../components/InlineAlert';
import type { ActivityDay } from '../../lib/api';
import { BAR_OPTIONS_SESSIONS, CHART_COLORS } from '../../lib/chartConfig';
import { formatNumber } from '../../lib/format';
import { ChartCard, ChartSlot } from './shared';
import { totalChange, type SessionStarts } from './sessionStarts';

type ActivityQuery = {
  data?: ActivityDay[];
  error: Error | null;
  isLoading: boolean;
  isFetching: boolean;
  refetch: () => unknown;
};

/** Read-only KPI card beside the selectable request metrics. */
export function SessionsStat({ started, before, compare }: { started: SessionStarts; before: SessionStarts; compare: boolean }) {
  return (
    <div className="an-kpi">
      <span>Sessions</span>
      <strong>{started ? formatNumber(started.total) : '—'}</strong>
      {compare && <small>{started && before?.complete ? totalChange(started.total, before.total) : '—'}</small>}
    </div>
  );
}

export function SessionStartsChart({ query, started }: { query: ActivityQuery; started: SessionStarts }) {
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
            caption="Main sessions by start day, excluding subagents. Agent, model and machine filters do not apply; daily counts cover up to one year of retained history."
          >
            <Bar
              data={{
                labels: started.labels,
                datasets: [{ label: 'Sessions', data: started.counts, backgroundColor: CHART_COLORS[0] }],
              }}
              options={{ ...BAR_OPTIONS_SESSIONS, plugins: { legend: { display: false } } }}
            />
          </ChartCard>
        )}
      </ChartSlot>
    </>
  );
}
