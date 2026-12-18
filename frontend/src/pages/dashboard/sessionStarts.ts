import type { ActivityDay } from '../../lib/api';

type Range = { from: string; to: string };
export type SessionStarts = ReturnType<typeof sessionStarts>;

/**
 * Main sessions started per day inside `range` (all retained days without
 * one). `complete` is false when retained history does not cover the range.
 */
export function sessionStarts(activity: ActivityDay[] | undefined, range: Range | undefined, days: number) {
  if (!activity) return undefined;
  const inRange = range ? activity.filter((d) => d.date >= range.from && d.date <= range.to) : activity;
  return {
    labels: inRange.map((d) => d.date),
    counts: inRange.map((d) => d.sessions),
    total: inRange.reduce((sum, d) => sum + d.sessions, 0),
    complete: !range || inRange.length === days,
  };
}

/** "+25.0%", "New" or "No change" against the previous period's total. */
export function totalChange(value: number, before: number | undefined) {
  if (before == null) return '—';
  if (before) return `${value > before ? '+' : ''}${((value / before - 1) * 100).toFixed(1)}%`;
  return value ? 'New' : 'No change';
}
