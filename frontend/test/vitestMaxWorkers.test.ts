import { describe, expect, it } from 'vitest';
import { DEFAULT_CI_MAX_WORKERS, vitestMaxWorkers } from './vitestMaxWorkers';

describe('vitestMaxWorkers', () => {
  it('leaves worker count uncapped outside CI', () => {
    expect(vitestMaxWorkers({})).toBeUndefined();
  });

  it('caps workers in CI to avoid saturating shared runners', () => {
    expect(vitestMaxWorkers({ CI: 'true' })).toBe(DEFAULT_CI_MAX_WORKERS);
  });

  it('honors a positive integer VITEST_MAX_WORKERS override', () => {
    expect(vitestMaxWorkers({ CI: 'true', VITEST_MAX_WORKERS: '2' })).toBe(2);
    expect(vitestMaxWorkers({ VITEST_MAX_WORKERS: ' 6 ' })).toBe(6);
  });

  it('ignores invalid or unsafe VITEST_MAX_WORKERS values and falls back to the CI default', () => {
    expect(vitestMaxWorkers({ CI: 'true', VITEST_MAX_WORKERS: '0' })).toBe(DEFAULT_CI_MAX_WORKERS);
    expect(vitestMaxWorkers({ CI: 'true', VITEST_MAX_WORKERS: '99999999999999999999' })).toBe(DEFAULT_CI_MAX_WORKERS);
    expect(vitestMaxWorkers({ VITEST_MAX_WORKERS: 'abc' })).toBeUndefined();
  });
});
