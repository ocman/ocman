import { useState } from 'react';
import { useAnalyticsView } from './analyticsView';
import './chartSetup';
import './ActivityTab.css';
import { InlineAlert } from '../../components/InlineAlert';
import { Bar, Line } from 'react-chartjs-2';
import type { ActivityDay, SessionConcurrency } from '../../lib/api';
import { BAR_OPTIONS_HOURLY, BAR_OPTIONS_SESSIONS, CHART_COLORS, LINE_INTERACTION } from '../../lib/chartConfig';
import { useActivity, useHourly, useSessionConcurrency } from '../../lib/queries';
import { AnalyticsFilters } from './AnalyticsFilters';
import { useDashboard } from './context';
import { ChartCard, ChartSlot, ChartSkeletons } from './shared';
import { RunTimeCharts } from './RunTimeCharts';

export function ActivityTab() {
  const { dirScope } = useDashboard();
  const v = useAnalyticsView();
  const days = v.days;
  const dir = dirScope || undefined;
  const params = { days: days || undefined, dir, ...v.range };
  const activityQ = useActivity({ days: 365, dir });
  const dailyQ = useActivity({ days: 365, dir, model: undefined });
  const hourlyQ = useHourly(params);
  const concurrencyQ = useSessionConcurrency(params);
  const daily = dailyQ.data?.filter((d) => !v.range || (d.date >= v.range.from && d.date <= v.range.to));
  const prior = v.previous && dailyQ.data?.filter((d) => d.date >= v.previous!.from && d.date <= v.previous!.to);
  const errors = queryErrors(activityQ.error, dailyQ.error, hourlyQ.error, concurrencyQ.error);

  return (
    <>
      <AnalyticsFilters compare view={v.filters().view} days={days} onDaysChange={v.filters().onDaysChange} />
      <RunTimeCharts range={v.range} days={days} dir={dir} />
      {errors.map((error) => (
        <InlineAlert key={error.message}>{error.message}</InlineAlert>
      ))}
      <ChartSlot isLoading={concurrencyQ.isLoading} label="Loading parallel sessions">
        <ParallelSessionsChart data={concurrencyQ.data} />
      </ChartSlot>
      <div className="analytics-chart-pair">
        <ChartSlot isLoading={dailyQ.isLoading} label="Loading daily messages">
          <ChartCard
            title="Daily Messages"
            caption={
              <>
                {prior && (
                  <div>
                    {prior.length === days
                      ? `Previous period · ${prior.reduce((sum, d) => sum + d.sessions, 0)} main sessions · ${prior.reduce((sum, d) => sum + d.messages, 0)} assistant turns`
                      : 'Previous period outside retained daily history'}
                  </div>
                )}
                Daily counts cover up to one year of retained history.
              </>
            }
          >
            <Bar
              data={{
                labels: daily?.map((day) => day.date.slice(5)) ?? [],
                datasets: [
                  {
                    label: 'User Prompts',
                    data: daily?.map((day) => day.userMessages) ?? [],
                    backgroundColor: 'rgba(166, 227, 161, 0.6)',
                    borderRadius: 0,
                  },
                  {
                    label: 'Assistant Turns',
                    data: daily?.map((day) => day.messages) ?? [],
                    backgroundColor: 'rgba(137, 180, 250, 0.6)',
                    borderRadius: 0,
                  },
                ],
              }}
              options={BAR_OPTIONS_SESSIONS}
            />
          </ChartCard>
        </ChartSlot>
        <ChartSlot isLoading={hourlyQ.isLoading} label="Loading sessions by hour">
          <ChartCard title="Sessions by Hour of Day" caption="Other includes external and unattributed starts.">
            <Bar
              data={{
                labels: hourlyQ.data?.map((hour) => `${hour.hour}:00`) ?? [],
                datasets: hourlyQ.data?.every((h) => h.subagents != null)
                  ? [
                      {
                        label: 'Interactive',
                        data: hourlyQ.data.map((h) => h.interactive ?? 0),
                        backgroundColor: CHART_COLORS[0],
                      },
                      {
                        label: 'Routines',
                        data: hourlyQ.data.map((h) => h.routines ?? 0),
                        backgroundColor: CHART_COLORS[2],
                      },
                      {
                        label: 'Other',
                        data: hourlyQ.data.map(
                          (h) => h.sessions - h.subagents! - (h.interactive ?? 0) - (h.routines ?? 0),
                        ),
                        backgroundColor: CHART_COLORS[3],
                      },
                      {
                        label: 'Subagents',
                        data: hourlyQ.data.map((h) => h.subagents!),
                        backgroundColor: CHART_COLORS[1],
                      },
                    ]
                  : [
                      {
                        label: 'Sessions',
                        data: hourlyQ.data?.map((h) => h.sessions) ?? [],
                        backgroundColor: CHART_COLORS[0],
                      },
                    ],
              }}
              options={BAR_OPTIONS_HOURLY}
            />
          </ChartCard>
        </ChartSlot>
      </div>
      {activityQ.isLoading && !activityQ.data && <ChartSkeletons labels={['Loading activity heatmap']} />}
      {(activityQ.data?.length ?? 0) > 0 && <HeatmapChart activity={activityQ.data ?? []} />}
    </>
  );
}

function ParallelSessionsChart({ data }: { data?: SessionConcurrency }) {
  return (
    <>
      <ChartCard title="Active Parallel Sessions"
        caption={`Peak per ${data?.bucketMs ? data.bucketMs / 3_600_000 : 1}-hour bucket on this machine. Includes tools and subagents from completed assistant timings; excludes idle gaps and unfinished messages.`}
      >
        <Line
          aria-label="Peak active parallel sessions over time"
          role="img"
          data={{
            datasets: [
              {
                label: 'Peak simultaneous sessions',
                data: data?.series.map((point) => ({ x: point.timestamp, y: point.sessions })) ?? [],
                borderColor: CHART_COLORS[0],
                pointRadius: data?.series.length === 1 ? 3 : 0,
                stepped: true,
              },
            ],
          }}
          options={{
            ...BAR_OPTIONS_HOURLY,
            interaction: LINE_INTERACTION,
            scales: {
              x: {
                type: 'linear',
                grid: { display: false },
                ticks: {
                  maxTicksLimit: 10,
                  callback: (value) =>
                    new Date(Number(value)).toLocaleString(undefined, {
                      month: 'short',
                      day: 'numeric',
                      hour: '2-digit',
                    }),
                },
              },
              y: { beginAtZero: true, ticks: { precision: 0 } },
            },
            plugins: {
              legend: { display: false },
              tooltip: {
                callbacks: {
                  title: (items) => (items.length ? new Date(Number(items[0].parsed.x)).toLocaleString() : ''),
                },
              },
            },
          }}
        />
      </ChartCard>
    </>
  );
}

function queryErrors(...errors: unknown[]) {
  return errors.filter((error): error is Error => error instanceof Error);
}

const CELL = 13;
const GAP = 2;
const DOW_WIDTH = 36;

function HeatmapChart({ activity }: { activity: ActivityDay[] }) {
  const [tooltip, setTooltip] = useState<{ text: string; x: number; y: number } | null>(null);
  const maxMessages = Math.max(...activity.map((day) => day.messages), 1);
  const totalMessages = activity.reduce((sum, day) => sum + day.messages, 0);
  const weeks: (ActivityDay | null)[][] = [];
  let week: (ActivityDay | null)[] = Array(new Date(`${activity[0].date}T00:00:00`).getDay()).fill(null);
  for (const day of activity) {
    week.push(day);
    if (week.length === 7) {
      weeks.push(week);
      week = [];
    }
  }
  while (week.length > 0 && week.length < 7) week.push(null);
  if (week.length > 0) weeks.push(week);
  const monthLabels: { week: number; label: string }[] = [];
  let lastMonth = -1;
  weeks.forEach((days, weekIndex) => {
    const first = days.find(Boolean);
    if (!first) return;
    const month = new Date(`${first.date}T00:00:00`).getMonth();
    if (month !== lastMonth) {
      monthLabels.push({
        week: weekIndex,
        label: new Date(`${first.date}T00:00:00`).toLocaleString('en-US', { month: 'short' }),
      });
      lastMonth = month;
    }
  });

  return (
    <div className="chart-card heatmap-card">
      <h3 id="activity-heatmap-title">Activity over the last 12 months</h3>
      <div
        className="heatmap-scroll"
        role="region"
        aria-labelledby="activity-heatmap-title"
        tabIndex={0}
        onKeyDown={(event) => {
          if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
          if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
          event.preventDefault();
          const week = CELL + GAP;
          event.currentTarget.scrollLeft += event.key === 'ArrowRight' ? week : -week;
        }}
      >
        <div className="heatmap-months" style={{ marginLeft: DOW_WIDTH }}>
          {monthLabels.map(({ week: weekIndex, label }) => (
            <span key={weekIndex} className="heatmap-month-label" style={{ left: weekIndex * (CELL + GAP) }}>
              {label}
            </span>
          ))}
        </div>
        <div style={{ display: 'flex' }}>
          <div className="heatmap-dow" style={{ width: DOW_WIDTH }}>
            {['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'].map((day, index) => (
              <div key={day} className="heatmap-dow-label" style={{ height: CELL, marginBottom: index < 6 ? GAP : 0 }}>
                {index % 2 === 1 ? day : ''}
              </div>
            ))}
          </div>
          <div className="heatmap-grid">
            {weeks.map((days, weekIndex) => (
              <div key={weekIndex} className="heatmap-week">
                {days.map((day, dayIndex) =>
                  day ? (
                    <div
                      key={day.date}
                      className="heatmap-day"
                      data-level={day.messages === 0 ? 0 : Math.min(4, Math.ceil((day.messages / maxMessages) * 4))}
                      style={{ width: CELL, height: CELL }}
                      onMouseEnter={(event) =>
                        setTooltip({
                          text: `${day.date}: ${day.messages} messages, ${day.sessions} sessions`,
                          x: event.clientX + 12,
                          y: event.clientY - 36,
                        })
                      }
                      onMouseLeave={() => setTooltip(null)}
                    />
                  ) : (
                    <div key={dayIndex} style={{ width: CELL, height: CELL }} />
                  ),
                )}
              </div>
            ))}
          </div>
        </div>
      </div>
      <div className="heatmap-footer">
        <span className="heatmap-summary">{totalMessages.toLocaleString()} messages in the last 12 months</span>
        <span className="heatmap-legend">
          <span className="heatmap-legend-label">Less</span>
          {[0, 1, 2, 3, 4].map((level) => (
            <span key={level} className="heatmap-legend-cell heatmap-day" data-level={level} />
          ))}
          <span className="heatmap-legend-label">More</span>
        </span>
      </div>
      {tooltip && (
        <div className="heatmap-tooltip" style={{ left: tooltip.x, top: tooltip.y }}>
          {tooltip.text}
        </div>
      )}
    </div>
  );
}
