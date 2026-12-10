const DESCRIPTIONS: Record<string, string> = {
  '': "Uses the model's own default effort",
  none: 'No extended reasoning',
  minimal: 'Minimal reasoning — fastest responses',
  low: 'Light reasoning — fast responses',
  medium: 'Balanced speed and depth',
  high: 'Deeper reasoning for complex problems — slower but stronger',
  xhigh: 'Extended reasoning for hard problems',
  max: 'Maximum reasoning — slowest and most thorough',
};

/** Steps `value` by `direction` through Default ('') followed by `options`, clamped. */
export function stepEffort(options: string[], value: string, direction: 1 | -1): string {
  const levels = ['', ...options];
  const index = Math.max(0, levels.indexOf(value));
  return levels[Math.min(levels.length - 1, Math.max(0, index + direction))];
}

/** One-line description of a reasoning level; '' for unknown levels. */
export function effortDescription(level: string): string {
  return DESCRIPTIONS[level] ?? '';
}
