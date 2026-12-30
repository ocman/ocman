import type { SubscriptionHistoryGroup, SubscriptionHistorySeries, SubscriptionQuotaPeriod } from './subscriptionHistorySeries';

const DAY = 86_400_000;
// A projection from the first hours of a period swings wildly.
export const MIN_PROJECTED_SHARE = 1 / 7;

export interface TimePoint { x: number; y: number | null }

// Providers include the duration in quota labels, sometimes beside a model name.
// Do not guess a period for labels such as "Rolling" or "Monthly".
export function periodMilliseconds(name: string): number | undefined {
  const duration = name.split(' · ').map(part => /^(\d+) (minute|hour|day)s?$/i.exec(part)).find(Boolean);
  if (!duration) return undefined;
  const units: Record<string, number> = { minute: 60_000, hour: 3_600_000, day: 86_400_000 };
  const milliseconds = Number(duration[1]) * units[duration[2].toLowerCase()];
  return Number.isFinite(milliseconds) && milliseconds > 0 ? milliseconds : undefined;
}

/**
 * When the period ending at `resetsAt` started. Monthly quotas start one
 * calendar month earlier; other labels without a duration stay unknown.
 */
export function quotaPeriodStart(label: string, resetsAt: number | undefined): number | undefined {
  if (resetsAt === undefined) return undefined;
  const duration = periodMilliseconds(label);
  if (duration) return resetsAt - duration;
  if (!/\bmonthly\b/i.test(label)) return undefined;
  const start = new Date(resetsAt);
  const day = start.getUTCDate();
  start.setUTCMonth(start.getUTCMonth() - 1);
  // The 31st has no counterpart in a shorter month: use that month's last day.
  if (start.getUTCDate() !== day) start.setUTCDate(0);
  return start.getTime();
}

const hasReading = (series: SubscriptionHistorySeries, min: number) => series.data.some(({ x, y }) => y !== null && x >= min);
const wasUsed = (series: SubscriptionHistorySeries, min: number) => series.data.some(({ x, y }) => y !== null && y > 0 && x >= min);

/**
 * Splits the quotas of one account by how they read best. Windows shorter than
 * a day reset too often for a burndown, so they become strips, unless the
 * account has nothing longer. Quotas nobody used in the range are only named.
 */
export function burndownLayout(series: SubscriptionHistorySeries[], min: number) {
  const current = series.filter(item => hasReading(item, min));
  const isShort = (item: SubscriptionHistorySeries) => (periodMilliseconds(item.label) ?? Infinity) < DAY;
  const used = current.filter(item => wasUsed(item, min));
  const hasLong = current.some(item => !isShort(item));
  return {
    plots: used.filter(item => !hasLong || !isShort(item)),
    strips: used.filter(item => hasLong && isShort(item)),
    unused: current.filter(item => !used.includes(item)),
  };
}

/** Quota left if every period were used evenly from its start until its reset. */
export function evenUseLine(label: string, periods: SubscriptionQuotaPeriod[], min: number, max: number): TimePoint[] {
  return periods.flatMap((period, index) => {
    const end = period.resetsAt;
    const start = quotaPeriodStart(label, end);
    if (end === undefined || start === undefined || period.peak <= 0) return [];
    const left = Math.max(min, start, index === 0 ? min : period.from);
    const right = Math.min(max, end, periods[index + 1]?.from ?? Infinity);
    if (right <= left) return [];
    const at = (x: number) => ({ x, y: 100 * (end - x) / (end - start) });
    return [at(left), at(right), { x: right, y: null }];
  });
}

export type BurndownState =
  | { kind: 'missing' }
  | { kind: 'stale' | 'unused' | 'empty' | 'unknown' | 'early'; left: number; at: number; resetsAt?: number }
  | { kind: 'lasts' | 'runs-out'; left: number; at: number; resetsAt: number; end: TimePoint & { y: number } };

/** Where a quota stands now and, once enough of its period passed, where it is heading. */
export function burndownState(series: SubscriptionHistorySeries, now: number, sampleIntervalMs: number): BurndownState {
  const reading = series.data.findLast(point => point.y !== null);
  const period = series.periods.at(-1);
  if (!reading || reading.y === null || !period) return { kind: 'missing' };
  const used = reading.y;
  const { resetsAt } = period;
  const base = { left: 100 - used, at: reading.x, resetsAt };
  if (now - reading.x > sampleIntervalMs * 3 || (resetsAt !== undefined && resetsAt <= now)) return { kind: 'stale', ...base };
  if (used <= 0) return { kind: 'unused', ...base };
  if (used >= 100) return { kind: 'empty', ...base };
  const start = quotaPeriodStart(series.label, resetsAt);
  if (resetsAt === undefined || start === undefined) return { kind: 'unknown', ...base };
  const elapsed = reading.x - start;
  if (elapsed < (resetsAt - start) * MIN_PROJECTED_SHARE) return { kind: 'early', ...base };
  const emptyAt = reading.x + (100 - used) * elapsed / used;
  return emptyAt < resetsAt
    ? { kind: 'runs-out', ...base, resetsAt, end: { x: emptyAt, y: 0 } }
    : { kind: 'lasts', ...base, resetsAt, end: { x: resetsAt, y: 100 - used * (resetsAt - start) / elapsed } };
}

/** Estimate the pace from the latest connected readings in the current quota period. */
export function recentPaceLine(series: SubscriptionHistorySeries, state: BurndownState): TimePoint[] {
  if (!('end' in state)) return [];
  const start = quotaPeriodStart(series.label, state.resetsAt);
  const period = series.periods.at(-1);
  if (start === undefined || !period) return [];
  const from = Math.max(start, period.from);
  // On a weekly quota, intervals one day older count half as much.
  const halfLife = (state.resetsAt - start) / 7;
  let weightedTime = 0;
  let weightedUsage = 0;
  let intervals = 0;
  for (let i = series.data.length - 1; i > 0; i--) {
    const reading = series.data[i];
    const previous = series.data[i - 1];
    if (previous.x < from || reading.y === null || previous.y === null) break;
    if (reading.x <= previous.x) continue;
    const duration = reading.x - previous.x;
    const age = state.at - reading.x + duration / 2;
    const weight = 2 ** (-age / halfLife);
    weightedTime += weight * duration;
    weightedUsage += weight * Math.max(0, reading.y - previous.y);
    intervals++;
  }
  if (intervals < 2) return [];
  const pace = weightedUsage / weightedTime;
  const leftAtReset = state.left - pace * (state.resetsAt - state.at);
  const end = leftAtReset <= 0
    ? { x: state.at + state.left / pace, y: 0 }
    : { x: state.resetsAt, y: leftAtReset };
  return [{ x: state.at, y: state.left }, end];
}

/** Evenly spaced local clock times, or midnights, for a time axis. */
export function timeTicks(min: number, max: number): { values: number[]; days: boolean } {
  const span = max - min;
  const hours = [1, 3, 6].find(step => span / (step * 3_600_000) <= 9);
  const days = [1, 2, 7, 14, 30, 60, 90].find(step => span / (step * DAY) <= 9) ?? Math.ceil(span / DAY / 9);
  const tick = new Date(min);
  if (hours) tick.setHours(Math.ceil((tick.getHours() + 1) / hours) * hours, 0, 0, 0);
  else tick.setHours(24, 0, 0, 0);
  const values: number[] = [];
  while (tick.getTime() <= max) {
    values.push(tick.getTime());
    if (hours) tick.setHours(tick.getHours() + hours);
    else tick.setDate(tick.getDate() + days);
  }
  return { values, days: !hours };
}

const colorSlots = new Map<string, number>();

/**
 * Color slot per account. Slots are remembered while the app is open, because
 * a different range can hide accounts and must not recolor the others.
 */
export function accountColorSlots(ids: string[]): Map<string, number> {
  const sorted = [...ids].sort();
  for (const id of sorted) if (!colorSlots.has(id)) colorSlots.set(id, colorSlots.size);
  return new Map(sorted.map(id => [id, colorSlots.get(id) ?? 0]));
}

export interface ComparisonLine {
  key: string;
  label: string;
  color: string | undefined;
  /** Tells apart the lines of a panel that share a color; 0 for the first. */
  style: number;
  data: SubscriptionHistorySeries['data'];
  /** The newest sample, or null when it had no reading. */
  latest: number | null;
}

/**
 * Groups the same quota window of every account, shortest first; budgets share
 * the last panel. Quotas an account did not use in the range are only named.
 */
export function comparisonPanels(groups: SubscriptionHistoryGroup[], min: number, colors: Map<string, string>) {
  const names = groups.map(group => group.name);
  const byTitle = new Map<string, { title: string; duration: number; lines: ComparisonLine[] }>();
  const unused: string[] = [];
  for (const group of groups) {
    const source = [group.platformName, group.machineName].filter(Boolean).join(' · ');
    const isShared = names.indexOf(group.name) !== names.lastIndexOf(group.name);
    const account = isShared && source ? `${group.name} (${source})` : group.name;
    const color = colors.get(group.id);
    const labelCounts = new Map<string, number>();
    for (const series of group.series) {
      if (!hasReading(series, min)) continue;
      const count = (labelCounts.get(series.label) ?? 0) + 1;
      labelCounts.set(series.label, count);
      const quota = `${account} · ${series.label}${count > 1 ? ` (${count})` : ''}`;
      if (!wasUsed(series, min)) {
        unused.push(quota);
        continue;
      }
      const isBudget = series.key.startsWith('budget:');
      const title = isBudget ? 'Budgets' : series.label;
      const panel = byTitle.get(title) ?? { title, duration: isBudget ? Infinity : periodMilliseconds(title) ?? Number.MAX_VALUE, lines: [] };
      panel.lines.push({
        key: `${group.id}:${series.key}`, label: isBudget ? quota : account, color, data: series.data,
        style: panel.lines.filter(line => line.color === color).length,
        latest: series.data.at(-1)?.y ?? null,
      });
      byTitle.set(title, panel);
    }
  }
  const panels = [...byTitle.values()].sort((a, b) => a.duration === b.duration ? 0 : a.duration - b.duration);
  return { panels, unused };
}
