import { defaults } from 'chart.js';
import type { Chart } from 'chart.js';
import { formatCompactNumber, formatCost, formatCurrency, formatSeconds } from './format';

// responsive, maintainAspectRatio and animation are set once on
// ChartJS.defaults in pages/dashboard/chartSetup.ts.

/**
 * Time-series x-axis for the dashboard's bar / line charts. Labels stay
 * horizontal; Chart.js skips labels instead of rotating dense buckets.
 */
export const TIME_X = { grid: { display: false }, ticks: { maxTicksLimit: 8, maxRotation: 0, autoSkip: true } } as const;

/**
 * Canvas charts cannot resolve var(), so colours are read from tokens.css
 * once. main.tsx loads the stylesheet before any chart module.
 */
function token(name: string): string {
  return typeof document === 'undefined' ? '' : getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

/**
 * Categorical palette used by the doughnut and stacked charts. Hand-
 * picked to read well on the dark theme; colours alternate so
 * adjacent slices in a doughnut don't blur together.
 */
export const CHART_COLORS = [
  '--blue', '--green', '--mauve', '--peach',
  '--red', '--sapphire', '--teal', '--yellow',
].map(token);

/** Colorblind-safe line colours, assigned in this order; later series share the last one. */
export const SERIES_COLORS = [
  '--series-1', '--series-2', '--series-3', '--series-4', '--series-5',
  '--series-6', '--series-7', '--series-8', '--series-other',
].map(token);
export const REFERENCE_LINE_COLOR = token('--subtext0');

/** Palette used for the stacked stop-reason breakdown. */
export const STOP_REASON_COLORS = [
  '--red', '--green', '--yellow', '--blue',
  '--mauve', '--peach', '--teal',
].map(token);

const LEGEND_COLOR = token('--subtext1');
const baseLegendLabels = { color: LEGEND_COLOR, boxWidth: 12, padding: 12 } as const;
/** Legend keys drawn as a short stroke in each line's own colour and dash, for line charts. */
export const LINE_LEGEND_LABELS = {
  usePointStyle: true,
  pointStyle: 'line',
  pointStyleWidth: 22,
  // Chart.js takes the key's width from the points, which is thinner than the line.
  generateLabels: (chart: Chart) =>
    defaults.plugins.legend.labels.generateLabels(chart).map((item) => ({ ...item, lineWidth: 2 })),
} as const;
const stackedInteraction = { mode: 'index' as const, intersect: false } as const;
export const LINE_INTERACTION = { mode: 'nearest', axis: 'x', intersect: false } as const;
type TooltipTotalItem = { parsed: { x?: number | null; y?: number | null } };
const tooltipTotal = (items: TooltipTotalItem[]) => `Total: ${formatCompactNumber(items.reduce((sum, item) => sum + Number(item.parsed.y ?? item.parsed.x ?? 0), 0))}`;
const tooltipCostTotal = (items: TooltipTotalItem[]) => `Total: ${formatCurrency(items.reduce((sum, item) => sum + Number(item.parsed.y ?? 0), 0), 2)}`;

/**
 * Tokens-per-second bar chart. Y-axis ticks are suffixed with
 * `Tok/s` so the unit is visible without a chart title.
 */
export const BAR_OPTIONS_TOKS = {
  plugins: { legend: { display: false } },
  scales: {
    x: TIME_X,
    y: { beginAtZero: true, ticks: { callback: (v: string | number) => `${v}Tok/s` } },
  },
} as const;

/** Duration bar chart with seconds suffix on the y-axis. */
export const BAR_OPTIONS_DURATION = {
  plugins: { legend: { position: 'bottom' as const, labels: baseLegendLabels } },
  scales: {
    x: TIME_X,
    y: { beginAtZero: true, ticks: { callback: (v: string | number) => `${v}s` } },
  },
} as const;

/**
 * Horizontal stacked waiting time per agent. Agent names read along the
 * category axis instead of as rotated tick labels.
 */
export const BAR_OPTIONS_WAIT_TIME = {
  indexAxis: 'y' as const,
  interaction: { mode: 'index' as const, axis: 'y' as const, intersect: false },
  plugins: {
    ...BAR_OPTIONS_DURATION.plugins,
    tooltip: {
      callbacks: {
        label: (item: { dataset: { label?: string }; parsed: { x: number | null } }) =>
          `${item.dataset.label ?? ''}: ${formatSeconds(Number(item.parsed.x ?? 0))}`,
      },
    },
  },
  scales: {
    x: { stacked: true, beginAtZero: true, ticks: { maxTicksLimit: 6, callback: (v: string | number) => formatSeconds(Number(v)) } },
    y: { stacked: true, grid: { display: false } },
  },
} as const;

/** Stacked bar chart using the compact-number formatter for values. */
export const BAR_OPTIONS_STACKED = {
  interaction: stackedInteraction,
  plugins: {
    legend: { position: 'bottom' as const, labels: baseLegendLabels },
    tooltip: { callbacks: { footer: tooltipTotal } },
  },
  scales: {
    x: { ...TIME_X, stacked: true },
    y: {
      stacked: true,
      beginAtZero: true,
      ticks: { callback: (v: string | number) => formatCompactNumber(Number(v)) },
    },
  },
} as const;

/** Pull request states, coloured as elsewhere in the app. Draft separates the red and green segments. */
export const PR_STATE_COLORS = {
  merged: token('--mauve'),
  open: token('--gh-green'),
  draft: token('--overlay1'),
  closed: token('--gh-red'),
};

/** Added lines above zero and removed lines below it, both labelled as positive counts. */
export const LINE_OPTIONS_LINES_CHANGED = {
  interaction: stackedInteraction,
  plugins: {
    legend: { position: 'bottom' as const, labels: baseLegendLabels },
    tooltip: {
      callbacks: {
        label: (item: { dataset: { label?: string }; parsed: { y: number | null } }) =>
          `${item.dataset.label ?? ''}: ${Math.abs(Number(item.parsed.y ?? 0)).toLocaleString()}`,
      },
    },
  },
  scales: {
    // Offset like a bar chart, so days line up with the chart above.
    x: { ...TIME_X, offset: true },
    y: { ticks: { callback: (v: string | number) => formatCompactNumber(Math.abs(Number(v))) } },
  },
} as const;

/**
 * Stacked estimated cost-per-day chart split by model.
 */
export const BAR_OPTIONS_COST_BY_MODEL = {
  interaction: stackedInteraction,
  plugins: {
    legend: { position: 'bottom' as const, labels: { ...baseLegendLabels, padding: 8, font: { size: 11 } } },
    tooltip: {
      filter: (ctx: { parsed: { y: number | null } }) => Number(ctx.parsed.y ?? 0) !== 0,
      callbacks: {
        label: (ctx: { dataset: { label?: string }; parsed: { y: number | null } }) =>
          `${ctx.dataset.label ?? ''}: ${formatCurrency(Number(ctx.parsed.y ?? 0), 2)}`,
        footer: tooltipCostTotal,
      },
    },
  },
  scales: {
    x: { ...TIME_X, stacked: true },
    y: {
      stacked: true,
      beginAtZero: true,
      ticks: { callback: (v: string | number) => formatCurrency(Number(v), 2) },
    },
  },
} as const;

/** Cache-efficiency line chart capped at 100 % with `%` suffix. */
export const LINE_OPTIONS_CACHE = {
  interaction: LINE_INTERACTION,
  plugins: { legend: { display: false } },
  scales: {
    x: TIME_X,
    y: {
      beginAtZero: true,
      max: 100,
      ticks: { callback: (v: string | number) => `${Number(v).toFixed(0)}%` },
    },
  },
} as const;

export const LINE_OPTIONS_DATABASE_SIZE = {
  interaction: LINE_INTERACTION,
  plugins: { legend: { position: 'bottom' as const, labels: { ...baseLegendLabels, ...LINE_LEGEND_LABELS } } },
  scales: {
    x: TIME_X,
    y: { type: 'logarithmic' as const, ticks: { callback: (v: string | number) => `${formatCompactNumber(Number(v))} MiB` } },
  },
} as const;

/** Doughnut chart with a right-side legend (stop-reason breakdown). */
export const DOUGHNUT_OPTIONS = {
  cutout: '62%',
  plugins: { legend: { position: 'right' as const, labels: baseLegendLabels } },
} as const;

export const COST_DOUGHNUT_OPTIONS = {
  ...DOUGHNUT_OPTIONS,
  plugins: {
    ...DOUGHNUT_OPTIONS.plugins,
    tooltip: {
      callbacks: {
        label: (context: { label?: string; parsed: number }) => `${context.label ?? ''}: ${formatCost(context.parsed)}`,
      },
    },
  },
} as const;

/**
 * Sessions-per-day bar chart. The custom tick callback only renders
 * the first / last / every-Nth label so a long range stays readable.
 */
export const BAR_OPTIONS_SESSIONS = {
  plugins: {
    legend: {
      position: 'bottom' as const,
      labels: { color: LEGEND_COLOR, boxWidth: 12, padding: 8, font: { size: 11 } },
    },
  },
  scales: {
    x: {
      grid: { display: false },
      ticks: {
        maxTicksLimit: 12,
        callback: (_: unknown, idx: number, ticks: unknown[]) =>
          idx === 0 || idx === ticks.length - 1 || idx % Math.ceil(ticks.length / 12) === 0
            ? undefined
            : null,
      },
    },
    y: { beginAtZero: true },
  },
} as const;

/** Hour-of-day bar chart (no legend, default ticks). */
export const BAR_OPTIONS_HOURLY = {
  plugins: { legend: { display: false } },
  scales: {
    x: { grid: { display: false } },
    y: { beginAtZero: true },
  },
} as const;

/** Horizontal stacked bars for tokens-by-model breakdown. */
export const BAR_OPTIONS_TOKENS_BY_MODEL = {
  indexAxis: 'y' as const,
  interaction: stackedInteraction,
  plugins: {
    legend: {
      position: 'bottom' as const,
      labels: { color: LEGEND_COLOR, boxWidth: 12, padding: 8, font: { size: 11 } },
    },
    tooltip: { callbacks: { footer: tooltipTotal } },
  },
  scales: {
    x: {
      beginAtZero: true,
      stacked: true,
      ticks: { callback: (v: string | number) => formatCompactNumber(Number(v)) },
    },
    y: { grid: { display: false }, stacked: true },
  },
} as const;

/** Stacked hourly tokens chart (24 buckets, compact-number labels). */
export const BAR_OPTIONS_HOURLY_TOKENS = {
  interaction: stackedInteraction,
  plugins: {
    legend: {
      position: 'bottom' as const,
      labels: { color: LEGEND_COLOR, boxWidth: 12, padding: 8, font: { size: 11 } },
    },
    tooltip: { callbacks: { footer: tooltipTotal } },
  },
  scales: {
    x: { stacked: true, grid: { display: false }, ticks: { maxRotation: 0, autoSkip: false } },
    y: {
      stacked: true,
      beginAtZero: true,
      ticks: { callback: (v: string | number) => formatCompactNumber(Number(v)) },
    },
  },
} as const;
