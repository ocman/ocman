const EFFORT_ORDER = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra'];
const effortRank = (level: string) => {
  const index = EFFORT_ORDER.indexOf(level.toLowerCase());
  return index < 0 ? EFFORT_ORDER.length : index;
};

/** Known levels increase in effort; custom variants keep their provider order. */
export function orderEffortOptions(options: readonly string[]): string[] {
  return [...new Set(options.filter(Boolean))].sort((a, b) => effortRank(a) - effortRank(b));
}

/** Steps through Default ('') followed by the ordered options, clamped. */
export function stepEffort(options: string[], value: string, direction: 1 | -1): string {
  const levels = ['', ...options];
  const index = Math.max(0, levels.indexOf(value));
  return levels[Math.min(levels.length - 1, Math.max(0, index + direction))];
}
