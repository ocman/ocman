import { MIN_PROJECTED_SHARE, quotaPeriodStart } from './subscriptionBurndown';

/** The current time, and when the shown usage was read. */
export interface UsageClock { now: number; readAt: number }

const STALE_AFTER_MS = 5 * 60_000;

export const isUsageStale = ({ now, readAt }: UsageClock) => now - readAt > STALE_AFTER_MS;

/** Percentage of a quota period passed at `at`, or undefined when its start is unknown or its reset is over. */
export function quotaElapsed(name: string, resetsAt: string | undefined, at: number): number | undefined {
  const reset = resetsAt ? Date.parse(resetsAt) : NaN;
  const start = Number.isFinite(reset) ? quotaPeriodStart(name, reset) : undefined;
  return start !== undefined && reset > at ? Math.max(0, 100 * (at - start) / (reset - start)) : undefined;
}

/**
 * Rates a quota by where its average pace ends: a warning means it runs out
 * before the reset. Without a known period, or too early in it to project,
 * only the total usage counts. `note` says the same in words.
 */
export function providerUsageLevel(percent: number, elapsedPercent?: number): { level: 'normal' | 'warning' | 'danger'; note?: string } {
  if (percent >= 100) return { level: 'danger', note: 'Used up' };
  const canProject = elapsedPercent !== undefined && elapsedPercent >= 100 * MIN_PROJECTED_SHARE;
  if (percent <= (canProject ? elapsedPercent : 80)) return { level: 'normal' };
  return { level: 'warning', note: canProject ? 'Runs out before the reset at this pace' : 'More than 80% used' };
}

/**
 * The elapsed time to show now, and the rating of the pace when usage was read.
 * Rating an old reading against the current time would make its pace look slower.
 */
export function quotaPace(name: string, percent: number, resetsAt: string | undefined, { now, readAt }: UsageClock) {
  const elapsed = quotaElapsed(name, resetsAt, now);
  return { elapsed, ...providerUsageLevel(percent, elapsed === undefined ? undefined : quotaElapsed(name, resetsAt, readAt)) };
}
