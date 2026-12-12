export const DEFAULT_CI_MAX_WORKERS = 4;

/**
 * Cap worker concurrency in CI so Vitest does not saturate shared runners
 * running Go and Playwright jobs alongside it. VITEST_MAX_WORKERS overrides
 * the cap everywhere.
 */
export function vitestMaxWorkers(env: NodeJS.ProcessEnv): number | undefined {
  const override = env.VITEST_MAX_WORKERS?.trim();
  if (override && /^[1-9]\d*$/.test(override)) {
    const parsed = Number(override);
    if (Number.isSafeInteger(parsed)) return parsed;
  }
  return env.CI ? DEFAULT_CI_MAX_WORKERS : undefined;
}
