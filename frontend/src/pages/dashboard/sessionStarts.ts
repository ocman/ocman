import type { ActivityDay } from '../../lib/api';

type Range = { from: string; to: string };
export type SessionStarts = NonNullable<ReturnType<typeof sessionStarts>>;

/**
 * Main sessions started per day inside `range` (every retained day without
 * one). Without `days`, activity is zero-filled over a calendar year whose
 * cutoff falls inside the first returned day, so that day is dropped.
 * `covered` counts the selected days with retained history; `complete` is true
 * only when every selected day has it, so totals for partly retained ranges
 * are not compared or read as zero.
 */
export function sessionStarts(activity: ActivityDay[] | undefined, range: Range | undefined, days: number) {
  if (!activity) return undefined;
  const retained = activity.slice(1);
  const inRange = range ? retained.filter((d) => d.date >= range.from && d.date <= range.to) : retained;
  return {
    labels: inRange.map((d) => d.date),
    counts: inRange.map((d) => d.sessions),
    total: inRange.reduce((sum, d) => sum + d.sessions, 0),
    covered: inRange.length,
    complete: !!range && inRange.length === days,
  };
}

/** A note explaining partial or missing coverage, if any. */
export function coverageNote(started: SessionStarts, ranged: boolean) {
  if (!ranged) return 'Last 12 months';
  if (started.covered === 0) return 'Outside retained history';
  return started.complete ? undefined : `Retained from ${started.labels[0]}`;
}

/** "+25.0%", "New" or "No change" against the previous period's total. */
export function totalChange(value: number, before: number | undefined) {
  if (before == null) return '—';
  if (before) return `${value > before ? '+' : ''}${((value / before - 1) * 100).toFixed(1)}%`;
  return value ? 'New' : 'No change';
}
