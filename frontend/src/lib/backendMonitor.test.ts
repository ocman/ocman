// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { APIError, fetchJSON, postJSON } from './api.requests';
import { isBackendDown, markBackendReachable, probeBackend, startBackendMonitor, useBackendStatus } from './backendStatus';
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
  expect(isBackendDown()).toBe(false);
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

it('gives a held read its full deadline again when the outage ends before it expires', async () => {
  down = true;
  await probeBackend();
  let respond = (_: Response) => {};
  const read = withDeadline(20_000, (signal) => fetchJSON('/api/slow', signal));
  const settled = vi.fn();
  void read.then(settled, settled);
  await advance(17_500);
  const answer = new Promise<Response>((resolve) => { respond = resolve; });
  vi.stubGlobal('fetch', vi.fn((url: string) => url === PROBE ? Promise.resolve(new Response('{}')) : answer));
  await advance(10_000); // past the original deadline
  expect(settled).not.toHaveBeenCalled();
  respond(new Response('{"ok":true}'));
  await expect(read).resolves.toEqual({ ok: true });
});

it('wakes the streams once when another answer than the probe ends the outage', async () => {
  const resumed = vi.fn();
  const unsubscribe = onPageResume(resumed);
  down = true;
  await probeBackend();
  markBackendReachable();
  markBackendReachable();
  expect(resumed).toHaveBeenCalledOnce();
  await probeBackend();
  stop(); // stopping the monitor is not a recovery
  expect(resumed).toHaveBeenCalledOnce();
  unsubscribe();
});

it('shows the notice after two failed probes, also just after the page returns', async () => {
  const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden');
  down = true;
  await probeBackend();
  await advance(10_000);
  expect(unreachable()).toBe(false);
  visibility.mockReturnValue('visible');
  document.dispatchEvent(new Event('visibilitychange'));
  await advance(4_000);
  expect(unreachable()).toBe(true);
  visibility.mockRestore();
});

it.each([200, 503])('cancels a read at once while the probe is running (answer %s)', async (status) => {
  let answer = (_: Response) => {};
  vi.stubGlobal('fetch', vi.fn((url: string) => url === PROBE
    ? new Promise<Response>((resolve) => { answer = resolve; })
    : Promise.resolve(new Response('broken', { status: 500 }))));
  const controller = new AbortController();
  const failed = vi.fn();
  void fetchJSON('/api/x', controller.signal).catch(failed);
  await advance(100);
  controller.abort();
  await advance(0);
  expect(failed).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ name: 'AbortError' }));
  answer(new Response('{}', { status }));
  await advance(0);
  expect(failed).toHaveBeenCalledOnce();
});

it('keeps the deadline of work the outage did not hold', async () => {
  const failed = vi.fn();
  void withDeadline(15_000, () => new Promise(() => {})).catch(failed);
  await advance(10_000);
  down = true;
  await probeBackend();
  down = false;
  await advance(2_000);
  expect(isBackendDown()).toBe(false);
  await advance(3_000);
  expect(failed).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ name: 'TimeoutError' }));
});
