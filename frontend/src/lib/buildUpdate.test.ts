// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { BUILD_CHECK_MS, watchBuildUpdate } from './buildUpdate';

const hash = 'a'.repeat(64);
const next = 'b'.repeat(64);
beforeEach(() => vi.useFakeTimers());
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); vi.restoreAllMocks(); });

describe('deployment build check', () => {

  it('ignores errors and checks on returning from a hidden tab', async () => {
    const fetch = vi.fn().mockRejectedValueOnce(new Error('offline')).mockResolvedValue(new Response(JSON.stringify({ hash: next })));
    vi.stubGlobal('fetch', fetch);
    const changed = vi.fn();
    const stop = watchBuildUpdate(hash, changed);
    await vi.advanceTimersByTimeAsync(0);
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(true);
    await vi.advanceTimersByTimeAsync(BUILD_CHECK_MS);
    expect(fetch).toHaveBeenCalledTimes(1);
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false);
    document.dispatchEvent(new Event('visibilitychange'));
    await vi.advanceTimersByTimeAsync(0);
    expect(changed).toHaveBeenCalledOnce();
    stop();
  });
});
