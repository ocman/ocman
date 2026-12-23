// @vitest-environment jsdom
import { act, render } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { BetaFeaturesSync } from './BetaFeaturesSync';
import { fetchJSON } from '../lib/api.requests';

vi.mock('../lib/api.requests', () => ({ fetchJSON: vi.fn(async () => ({ factory: false })), postJSON: vi.fn() }));
let hidden = false;
beforeEach(() => {
  vi.useFakeTimers();
  vi.mocked(fetchJSON).mockClear();
  hidden = false;
  vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
});
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); });
async function visibility(value: boolean) {
  hidden = value;
  await act(async () => { document.dispatchEvent(new Event('visibilitychange')); });
}

it('does not load on hidden mount, deduplicates focus/resume and cleans up in-flight work', async () => {
  hidden = true;
  let finish!: (value: { factory: boolean }) => void;
  vi.mocked(fetchJSON).mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
  const view = render(<BetaFeaturesSync />);
  expect(fetchJSON).not.toHaveBeenCalled();
  await visibility(false);
  await act(async () => {
    window.dispatchEvent(new Event('focus'));
    window.dispatchEvent(new Event('online'));
    await vi.advanceTimersByTimeAsync(30_000);
  });
  expect(fetchJSON).toHaveBeenCalledTimes(1);
  view.unmount();
  await act(async () => { finish({ factory: true }); });
  await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
  expect(fetchJSON).toHaveBeenCalledTimes(1);
});

it('backs off while the setting cannot be read and bounds a stalled read', async () => {
  vi.mocked(fetchJSON).mockRejectedValue(new Error('overloaded'));
  const view = render(<BetaFeaturesSync />);
  // Polls at 0, 10, 30, 70 and 130s.
  await act(async () => { await vi.advanceTimersByTimeAsync(180_000); });
  expect(fetchJSON).toHaveBeenCalledTimes(5);
  vi.mocked(fetchJSON).mockImplementation(() => new Promise(() => {}));
  await act(async () => { await vi.advanceTimersByTimeAsync(10_000); });
  const signal = vi.mocked(fetchJSON).mock.lastCall?.[1];
  expect(signal?.aborted).toBe(false);
  await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
  expect(signal?.aborted).toBe(true);
  view.unmount();
});
