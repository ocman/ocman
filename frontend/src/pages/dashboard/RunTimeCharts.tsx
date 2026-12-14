import { Bar } from 'react-chartjs-2';
import './chartSetup';
import { InlineAlert } from '../../components/InlineAlert';
import { BAR_OPTIONS_HOURLY, CHART_COLORS } from '../../lib/chartConfig';
import { durationScale, formatDayLabel, formatSeconds } from '../../lib/format';
import { useAgentRunHours, useUIUsage } from '../../lib/queries';
import { ChartCard, ChartSlot } from './shared';

export function ForegroundUsage() {
  const usage = useUIUsage(30);
  const active = usage.data;
  const seconds = active?.map((day) => day.activeSeconds) ?? [];
  const totalSeconds = seconds.reduce((sum, value) => sum + value, 0);
  const average = totalSeconds / (seconds.length || 1);
  const scale = durationScale(Math.max(0, ...seconds));
  return (
    <>
      {[usage.error]
        .filter((error): error is Error => error instanceof Error)
        .map((error, index) => (
          <InlineAlert key={index}>{error.message}</InlineAlert>
        ))}
      <p className="analytics-scope-note">
        {formatSeconds(totalSeconds)} in ocman · {formatSeconds(average)} per day
      </p>
      <ChartSlot isLoading={usage.isLoading} label="Loading active time in ocman">
        <ChartCard title="Active Time in Ocman per Day">
          <Bar
            aria-label={`Active ${scale.unit.toLowerCase()} in ocman per day`}
            role="img"
            data={{
              labels: active?.map((day) => formatDayLabel(day.date)) ?? [],
              datasets: [
                {
                  label: scale.unit,
                  data: seconds.map((value) => value / scale.divisor),
                  backgroundColor: CHART_COLORS[0],
                },
              ],
            }}
            options={{
              ...BAR_OPTIONS_HOURLY,
              scales: {
                x: { grid: { display: false }, ticks: { maxRotation: 0, autoSkip: true, maxTicksLimit: 8 } },
                y: { beginAtZero: true, title: { display: true, text: scale.unit } },
              },
            }}
          />
        </ChartCard>
      </ChartSlot>
      <p className="analytics-scope-note">
        Foreground use, excluding inactivity longer than five minutes. UTC days; all browsers and devices on this
        installation count once. Not project-scoped. Tracking starts with this version.
      </p>
    </>
  );
}

export function RunTimeCharts({
  days,
  dir,
  range,
}: {
  days: number;
  dir?: string;
  range?: { from: string; to: string };
}) {
  const agents = useAgentRunHours({ days: days || undefined, dir, ...range });
  const width =
    agents.data && agents.data.length > 1 ? (agents.data[1].timestamp - agents.data[0].timestamp) / 3600000 : 1;
  return (
    <>
      {agents.error && <InlineAlert>{agents.error.message}</InlineAlert>}
      <ChartSlot isLoading={agents.isLoading} label="Loading agent run minutes">
        <ChartCard title={width > 1 ? `Agent Run Minutes per ${width} Hours` : 'Agent Run Minutes per Hour'}>
          <Bar
            aria-label={`Agent run minutes per ${width} hour bucket`}
            role="img"
            data={{
              datasets: [
                {
                  label: 'Agent minutes',
                  data: agents.data?.map((point) => ({ x: point.timestamp, y: point.minutes })) ?? [],
                  backgroundColor: CHART_COLORS[1],
                },
              ],
            }}
            options={{
              ...BAR_OPTIONS_HOURLY,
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
                        timeZone: 'UTC',
                      }),
                  },
                },
                y: { beginAtZero: true, title: { display: true, text: 'Agent minutes' } },
              },
              plugins: {
                legend: { display: false },
                tooltip: {
                  callbacks: {
                    title: (items) =>
                      items.length ? `${new Date(Number(items[0].parsed.x)).toISOString().slice(0, 13)}:00 UTC` : '',
                    label: (item) => `${Number(item.parsed.y).toFixed(1)} agent minutes`,
                  },
                },
              },
            }}
          />
        </ChartCard>
      </ChartSlot>
      <p className="analytics-scope-note">
        UTC hours on this machine, from completed assistant timings. Includes tools and subagents; excludes gaps,
        recorded human waits and question-tool waits. Parallel agents add together, so an hour can exceed 60 minutes.
        Unrecorded historical permission waits cannot be excluded.
      </p>
    </>
  );
}
