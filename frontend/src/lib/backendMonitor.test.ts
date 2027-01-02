// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { APIError, fetchJSON, postJSON } from './api.requests';
import { backendRecovery, markBackendReachable, probeBackend, startBackendMonitor, useBackendStatus } from './backendStatus';
import { withDeadline } from './coalescedRefresh';
import { onPageResume } from './pageResume';

const PROBE = '/api/auth/me';
let down: boolean | number;
let calls: string[];
let stop: () => void;

beforeEach(() => {
  vi.useFakeTimers();
  down = false; calls = [];
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    calls.push(url);
    if (down === true) throw new TypeError('Failed to fetch');
    if (down) return new Response('', { status: down });
    if (url === '/api/broken') return new Response('broken', { status: 500 });
    return new Response('{"ok":true}');
  }));
  markBackendReachable();
  stop = startBackendMonitor();
});
afterEach(() => {
  stop();
  markBackendReachable();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const advance = (ms: number) => vi.advanceTimersByTimeAsync(ms);
const unreachable = () => useBackendStatus.getState().unreachable;

// 503 is what a starting ocman and the dev proxy answer; 502 a reverse proxy.
it.each([true, 502, 503])('holds reads during an outage (%s) and repeats them once the backend is back', async (failure) => {
  down = failure;
  const settled = vi.fn();
  const read = fetchJSON('/api/x');
  void read.then(settled, settled);
  await advance(2_500);
  expect(unreachable()).toBe(true);

  // A read started during the outage is not sent at all.
  const late = fetchJSON('/api/late');
  void late.then(settled, settled);
  await advance(60_000);
  expect(settled).not.toHaveBeenCalled();
  expect(calls).not.toContain('/api/late');

  const resumed = vi.fn();
  const unsubscribe = onPageResume(resumed);
  down = false;
  await advance(2_000);
  await expect(read).resolves.toEqual({ ok: true });
  await expect(late).resolves.toEqual({ ok: true });
  expect(unreachable()).toBe(false);
  expect(resumed).toHaveBeenCalledOnce();
  unsubscribe();

  const probes = calls.filter((url) => url === PROBE).length;
  await advance(60_000);
  expect(calls.filter((url) => url === PROBE)).toHaveLength(probes);
});

it('reports the failure of one endpoint while the backend is alive', async () => {
  await expect(fetchJSON('/api/broken')).rejects.toBeInstanceOf(APIError);
  expect(calls).toEqual(['/api/broken', PROBE]);
  expect(unreachable()).toBe(false);
});

it('fails writes at once and never repeats them', async () => {
  down = true;
  await expect(postJSON('/api/x', {})).rejects.toThrow('Could not connect');
  await advance(2_500);
  expect(unreachable()).toBe(true);
  down = false;
  await advance(5_000);
  expect(calls.filter((url) => url === '/api/x')).toHaveLength(1);
});

it('shows no notice for a single failed probe', async () => {
  down = true;
  await probeBackend();
  expect(unreachable()).toBe(false);
  down = false;
  await advance(2_000);
  expect(unreachable()).toBe(false);
  expect(backendRecovery()).toBeNull();
});

it('counts a probe that never answers as a failure', async () => {
  vi.stubGlobal('fetch', vi.fn((_url: string, init: RequestInit) => new Promise((_, reject) => {
    init.signal!.addEventListener('abort', () => reject(init.signal!.reason as Error));
  })));
  const alive = probeBackend();
  await advance(5_000);
  await expect(alive).resolves.toBe(false);
});

it('lets a held read be cancelled', async () => {
  down = true;
  await probeBackend();
  const controller = new AbortController();
  const read = fetchJSON('/api/x', controller.signal);
  controller.abort();
  await expect(read).rejects.toMatchObject({ name: 'AbortError' });
  await expect(fetchJSON('/api/x', controller.signal)).rejects.toMatchObject({ name: 'AbortError' });
});

it('restarts a deadline after the outage instead of timing out during it', async () => {
  down = true;
  await probeBackend();
  const settled = vi.fn();
  const read = withDeadline(15_000, (signal) => fetchJSON('/api/x', signal));
  void read.then(settled, settled);
  await advance(60_000);
  expect(settled).not.toHaveBeenCalled();
  down = false;
  await advance(2_000);
  await expect(read).resolves.toEqual({ ok: true });

  // A request that ignores recovery still ends.
  down = true;
  await probeBackend();
  const stuck = expect(withDeadline(15_000, () => new Promise(() => {}))).rejects.toMatchObject({ name: 'TimeoutError' });
  await advance(16_000);
  down = false;
  await advance(20_000);
  await stuck;
});

it('releases held reads when monitoring stops', async () => {
  down = true;
  const read = expect(fetchJSON('/api/x')).rejects.toThrow('Could not connect');
  await advance(100);
  stop();
  stop();
  await read;
});
