import { MIN_PROJECTED_SHARE } from './subscriptionBurndown';

/**
 * Colors a quota by where its average pace ends: a warning means it runs out
 * before the reset. Without a known period, or too early in it to project,
 * only the total usage counts.
 */
export function providerUsageLevel(percent: number, elapsedPercent?: number) {
  if (percent >= 100) return 'danger';
  const canProject = elapsedPercent !== undefined && elapsedPercent >= 100 * MIN_PROJECTED_SHARE;
  return percent > (canProject ? elapsedPercent : 80) ? 'warning' : 'normal';
}
