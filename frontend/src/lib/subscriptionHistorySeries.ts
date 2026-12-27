import type { SubscriptionUsageHistory, SubscriptionUsageSample } from './providerUsageHistory';

interface Observation {
  key: string;
  label: string;
  percent: number;
  reset?: string;
}

/** One quota period: from its first reading until the quota was reset. */
export interface SubscriptionQuotaPeriod {
  from: number;
  to: number;
  /** Highest usage percentage read in this period. */
  peak: number;
  resetsAt?: number;
  plan?: string;
}

export interface SubscriptionHistorySeries {
  key: string;
  label: string;
  data: { x: number; y: number | null; lineBreak?: true }[];
  periods: SubscriptionQuotaPeriod[];
}

export interface SubscriptionHistoryGroup {
  id: string;
  name: string;
  platformName?: string;
  machineName?: string;
  series: SubscriptionHistorySeries[];
}

const RESET_TOLERANCE_MS = 60_000;

/**
 * Reported reset times are not stable: they jitter by a second between
 * readings, and an idle rolling window reports a later one every time. Only
 * treat a change as a reset when usage or elapsed time confirms it. A shift
 * within the tolerance is always jitter, even past the old reset: a real reset
 * moves the time by a whole quota period.
 */
function quotaWasReset(previous: { at: number; percent: number; resetsAt?: number }, next: { at: number; percent: number; resetsAt?: number }): boolean {
  const drop = previous.percent - next.percent;
  if (drop > 1) return true;
  if (previous.resetsAt === undefined || next.resetsAt === undefined) return drop > 0 && previous.resetsAt !== next.resetsAt;
  const moved = next.resetsAt - previous.resetsAt;
  if (moved <= RESET_TOLERANCE_MS) return false;
  return drop > 0 || next.at >= previous.resetsAt || moved > next.at - previous.at + RESET_TOLERANCE_MS;
}

function observations(sample: SubscriptionUsageSample): Observation[] {
  if (sample.provider.status !== 'ok') return [];
  return [
    ...sample.provider.windows.map(window => ({ key: `window:${window.name}`, label: window.name, percent: window.usedPercent, reset: window.resetsAt })),
    ...(sample.provider.budgets ?? []).map(budget => ({
      key: `budget:${budget.id ?? budget.name}`,
      label: [budget.name, budget.description].filter(Boolean).join(' · '),
      percent: budget.limitUSD > 0 ? budget.spentUSD / budget.limitUSD * 100 : 100,
      reset: budget.resetsAt,
    })),
  ];
}

// Plot observations, never cumulative usage estimates. Break a line at quota
// resets, plan changes and missing probes, including periods Ocman was stopped.
export function subscriptionHistorySeries(history: SubscriptionUsageHistory): SubscriptionHistoryGroup[] {
  const groups = new Map<string, SubscriptionUsageSample[]>();
  for (const sample of history.samples) {
    const samples = groups.get(sample.provider.id) ?? [];
    samples.push(sample);
    groups.set(sample.provider.id, samples);
  }
  return [...groups].map(([id, unsorted]) => {
    const samples = [...unsorted].sort((a, b) => a.sampledAt - b.sampledAt);
    const definitions = new Map<string, Observation>();
    for (const sample of samples) for (const metric of observations(sample)) definitions.set(metric.key, metric);
    const series: SubscriptionHistorySeries[] = [...definitions.values()].map(metric => {
      let connected: { at: number; interval: number } | undefined;
      let latest: { at: number; percent: number; resetsAt?: number } | undefined;
      const data: SubscriptionHistorySeries['data'] = [];
      const periods: SubscriptionQuotaPeriod[] = [];
      for (const sample of samples) {
        const at = sample.sampledAt;
        const value = observations(sample).find(item => item.key === metric.key);
        if (!value) {
          data.push({ x: at, y: null });
          connected = undefined;
          continue;
        }
        const interval = sample.sampleIntervalMs ?? history.sampleIntervalMs;
        const percent = Math.max(0, Math.min(100, value.percent));
        const reset = value.reset ? Date.parse(value.reset) : NaN;
        const reading = { at, percent, resetsAt: Number.isFinite(reset) ? reset : undefined };
        const plan = sample.provider.plan;
        let period = periods.at(-1);
        const startsPeriod = !period || !latest || period.plan !== plan || quotaWasReset(latest, reading);
        if (connected && (startsPeriod || at - connected.at > Math.max(connected.interval, interval) * 2)) {
          // This point breaks the line but is not a sampled reading.
          data.push({ x: at - 1, y: null, lineBreak: true });
        }
        data.push({ x: at, y: percent });
        if (!period || startsPeriod) {
          period = { from: at, to: at, peak: percent, plan };
          periods.push(period);
        }
        period.to = at;
        period.peak = Math.max(period.peak, percent);
        period.resetsAt = reading.resetsAt ?? period.resetsAt;
        connected = { at, interval };
        latest = reading;
      }
      return { key: metric.key, label: metric.label, data, periods };
    });
    const latest = samples[samples.length - 1].provider;
    return { id, name: latest.name, platformName: latest.platformName, machineName: latest.machineName, series };
  }).filter(group => group.series.length > 0);
}
