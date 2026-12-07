// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { APIError, fetchJSON } from './api';
import { markBackendReachable, useBackendStatus } from './backendStatus';

function setVisibility(state: DocumentVisibilityState): void {
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => state });
  document.dispatchEvent(new Event('visibilitychange'));
}

beforeEach(() => {
  markBackendReachable(); // resets the consecutive-failure count
  useBackendStatus.setState({ unreachable: false, since: null, error: null });
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
  // Restore jsdom's own getter.
  delete (document as { visibilityState?: unknown }).visibilityState;
});

describe('api.ts backend status wiring', () => {

  it('flags a gateway 502 but not a backend 503', async () => {
    vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(new Response('', { status: 503 }))));
    await expect(fetchJSON('/api/x')).rejects.toBeInstanceOf(APIError);
    expect(useBackendStatus.getState().unreachable).toBe(false);

    vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(new Response('', { status: 502, statusText: 'Bad Gateway' }))));
    await expect(fetchJSON('/api/x')).rejects.toBeInstanceOf(APIError);
    expect(useBackendStatus.getState()).toMatchObject({ unreachable: true, error: 'HTTP 502 Bad Gateway' });
  });

  it('ignores network failures while the page is hidden', async () => {
    setVisibility('hidden');
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new TypeError('Load failed'))));
    await expect(fetchJSON('/api/x')).rejects.toThrow();
    await expect(fetchJSON('/api/x')).rejects.toThrow();
    expect(useBackendStatus.getState().unreachable).toBe(false);
  });

});
