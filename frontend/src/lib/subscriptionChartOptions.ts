import type { Plugin, Scale } from 'chart.js';
import { LINE_INTERACTION, REFERENCE_LINE_COLOR } from './chartConfig';
import { formatFullDateTime } from './format';
import { timeTicks } from './subscriptionBurndown';

/** Fixed axis width, so strips below a chart line up with its time axis. */
export const SUBSCRIPTION_AXIS_WIDTH = 44;
/** Room right of the plot for half of the last time label. */
export const SUBSCRIPTION_PLOT_INSET = 20;

const percent = (value: unknown) => `${Math.round(Number(value))}%`;

/** Time axis and percentage scale shared by the burndown and comparison charts. */
export function subscriptionChartOptions(min: number, max: number, suffix: string) {
  const { values, days } = timeTicks(min, max);
  return {
    interaction: LINE_INTERACTION,
    layout: { padding: { top: 16, right: SUBSCRIPTION_PLOT_INSET } },
    // Usage moves in steps; mitered joins would draw a spike at every one.
    elements: { line: { borderJoinStyle: 'round' as const } },
    scales: {
      x: {
        type: 'linear' as const, min, max, grid: { display: false },
        afterBuildTicks: (axis: Scale) => { axis.ticks = values.map(value => ({ value })); },
        // The labels may overhang the plot; padding would shift it away from the strips.
        afterFit: (axis: Scale) => { axis.paddingLeft = 0; axis.paddingRight = 0; },
        ticks: {
          maxRotation: 0, autoSkipPadding: 12,
          callback: (value: string | number) => new Date(Number(value)).toLocaleString('en-US', days
            ? { month: 'short', day: 'numeric' }
            : { hour: '2-digit', minute: '2-digit', hour12: false }),
        },
      },
      y: {
        min: 0, max: 100,
        afterFit: (axis: Scale) => { axis.width = SUBSCRIPTION_AXIS_WIDTH; },
        ticks: { stepSize: 50, callback: percent },
      },
    },
    plugins: {
      legend: { display: false },
      tooltip: { callbacks: {
        title: (items: { parsed: { x: number | null } }[]) => items.length ? formatFullDateTime(Number(items[0].parsed.x)) : '',
        label: (item: { dataset: { label?: string }; parsed: { y: number | null } }) => `${item.dataset.label}: ${percent(item.parsed.y)} ${suffix}`,
      } },
    },
  };
}

/** Separates recorded readings from the projection. */
export function nowMarker(now: number): Plugin<'line'> {
  return {
    id: 'subscriptionNow',
    afterDatasetsDraw: ({ ctx, chartArea, scales }) => {
      const x = scales.x.getPixelForValue(now);
      if (x >= chartArea.right) return;
      ctx.save();
      ctx.strokeStyle = ctx.fillStyle = REFERENCE_LINE_COLOR;
      ctx.beginPath();
      ctx.moveTo(x, chartArea.top);
      ctx.lineTo(x, chartArea.bottom);
      ctx.stroke();
      ctx.textAlign = 'center';
      ctx.textBaseline = 'bottom';
      ctx.fillText('Now', x, chartArea.top - 2);
      ctx.restore();
    },
  };
}
