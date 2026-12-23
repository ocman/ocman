import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { settleWithin } from './settleWithin';

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); });

it('waits for work that finishes in time', async () => {
  await expect(settleWithin(Promise.resolve(), 100)).resolves.toBe(true);
  expect(vi.getTimerCount()).toBe(0);
});

it('stops waiting for work that never settles', async () => {
  const settled = settleWithin(new Promise(() => {}), 100);
  await vi.advanceTimersByTimeAsync(100);
  await expect(settled).resolves.toBe(false);
});

it('passes a failure through', async () => {
  await expect(settleWithin(Promise.reject(new Error('closed')), 100)).rejects.toThrow('closed');
  expect(vi.getTimerCount()).toBe(0);
});
