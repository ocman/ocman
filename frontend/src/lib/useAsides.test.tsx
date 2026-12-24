// @vitest-environment jsdom
import type { ReactNode } from 'react';
import { act, renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { Aside } from './asides';
import { useAsides } from './useAsides';
import { __handleAsidesChangedForTests } from './useGlobalEvents';

const aside = (status: 'answering' | 'answered', answer = ''): Aside => ({ number: 1, askedAt: 1, exchanges: [{ id: 1, question: 'why?', answer, status, askedAt: 1 }] });
let responses: Aside[][];
const requests: { url: string; method: string; body: unknown }[] = [];

beforeEach(() => {
  requests.length = 0;
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    requests.push({ url, method: init?.method ?? 'GET', body: init?.body ? JSON.parse(String(init.body)) : undefined });
    const asides = responses.length > 1 ? responses.shift() : responses[0];
    return new Response(JSON.stringify({ asides, number: 1 }), { headers: { 'Content-Type': 'application/json' } });
  }));
});
afterEach(() => { vi.useRealTimers(); vi.unstubAllGlobals(); });

function mount(platform = 'one', remote = false) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  return renderHook((props: { platform: string }) => useAsides('s1', props.platform, true, remote), { wrapper, initialProps: { platform } });
}

it('asks and replies on the aside routes only', async () => {
  responses = [[], [aside('answered', 'because')]];
  const { result } = mount();
  await waitFor(() => expect(result.current.asides).toEqual([]));
  await act(async () => { expect(await result.current.ask({ question: 'why?' })).toBe(1); });
  await waitFor(() => expect(result.current.context.byNumber.get(1)?.exchanges[0].answer).toBe('because'));
  await act(async () => { await result.current.ask({ number: 1, question: 'more?' }); await result.current.context.operate(1, 'dismiss'); });
  expect(requests.filter((r) => r.method === 'POST')).toEqual([
    { url: '/api/session/s1/asides?platform=one', method: 'POST', body: { question: 'why?' } },
    { url: '/api/session/s1/asides/1/reply?platform=one', method: 'POST', body: { question: 'more?' } },
    { url: '/api/session/s1/asides/1/dismiss?platform=one', method: 'POST', body: undefined },
  ]);
});

it('polls while an answer is pending, then stops', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  responses = [[aside('answering')], [aside('answered', 'because')]];
  const { result } = mount();
  await waitFor(() => expect(result.current.asides).toHaveLength(1));
  await act(() => vi.advanceTimersByTimeAsync(2_100));
  await waitFor(() => expect(result.current.asides?.[0].exchanges[0].status).toBe('answered'));
  const settled = requests.length;
  await act(() => vi.advanceTimersByTimeAsync(10_000));
  expect(requests).toHaveLength(settled);
});

it('sees what another machine did to a settled card', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  responses = [[aside('answered', 'one')], [aside('answered', 'two')]];
  const { result } = mount('one', true);
  await waitFor(() => expect(result.current.asides?.[0].exchanges[0].answer).toBe('one'));
  await act(() => vi.advanceTimersByTimeAsync(15_100));
  await waitFor(() => expect(result.current.asides?.[0].exchanges[0].answer).toBe('two'));
});

it('asks a machine that went away less and less, and recovers', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  responses = [[aside('answered', 'one')]];
  const { result } = mount('one', true);
  await waitFor(() => expect(result.current.asides).toHaveLength(1));
  const answer = vi.mocked(fetch).getMockImplementation()!;
  vi.mocked(fetch).mockClear().mockImplementation(async () => new Response('offline', { status: 503 }));
  await act(() => vi.advanceTimersByTimeAsync(150_000));
  expect(vi.mocked(fetch).mock.calls.length).toBeLessThanOrEqual(5); // ten without backoff
  expect(result.current.asides).toHaveLength(1);
  vi.mocked(fetch).mockImplementation(answer);
  responses = [[aside('answered', 'two')]];
  await act(() => vi.advanceTimersByTimeAsync(61_000));
  await waitFor(() => expect(result.current.asides?.[0].exchanges[0].answer).toBe('two'));
});

it('refetches on its own change event and keeps cards across a platform switch', async () => {
  responses = [[aside('answered', 'one')], [aside('answered', 'two')]];
  const { result, rerender } = mount();
  await waitFor(() => expect(result.current.asides?.[0].exchanges[0].answer).toBe('one'));
  act(() => __handleAsidesChangedForTests('{"sessionID":"other"}'));
  expect(requests).toHaveLength(1);
  act(() => __handleAsidesChangedForTests('{"sessionID":"s1"}'));
  await waitFor(() => expect(result.current.asides?.[0].exchanges[0].answer).toBe('two'));
  rerender({ platform: 'two' });
  expect(result.current.asides).toHaveLength(1);
  await waitFor(() => expect(requests.at(-1)?.url).toContain('platform=two'));
});

it('keeps both changes when two replies arrive in the wrong order', async () => {
  const card = (number: number, dismissed = false): Aside => ({ ...aside('answered', 'a'), number, dismissed });
  const pending: Record<string, (asides: Aside[]) => void> = {};
  let reads = 0;
  vi.stubGlobal('fetch', vi.fn((url: string, init?: RequestInit) => {
    const number = Number(/asides\/(\d)/.exec(url)?.[1]);
    const reply = (asides: Aside[]) => new Response(JSON.stringify({ asides, number }), { headers: { 'Content-Type': 'application/json' } });
    // Later reads never answer, so only the operations' own replies count.
    if (init?.method !== 'POST') return reads++ ? new Promise(() => {}) : Promise.resolve(reply([card(1), card(2)]));
    return new Promise((resolve) => { pending[number] = (asides) => resolve(reply(asides)); });
  }));
  const { result } = mount();
  await waitFor(() => expect(result.current.asides).toHaveLength(2));
  await act(async () => {
    const first = result.current.context.operate(1, 'dismiss');
    const second = result.current.context.operate(2, 'dismiss');
    await vi.waitFor(() => expect(Object.keys(pending)).toHaveLength(2));
    pending[2]([card(1, true), card(2, true)]);
    await second;
    pending[1]([card(1, true), card(2)]);
    await first;
  });
  await waitFor(() => expect(result.current.asides?.map((entry) => entry.dismissed)).toEqual([true, true]));
  expect(reads).toBeGreaterThan(1);
});

it('reads again on request, and says so when it cannot', async () => {
  responses = [[aside('answering')], [aside('answered', 'because')]];
  const { result } = mount();
  await waitFor(() => expect(result.current.asides).toHaveLength(1));
  await act(async () => { expect((await result.current.context.refresh?.())?.get(1)?.exchanges[0].status).toBe('answered'); });
  vi.stubGlobal('fetch', vi.fn(async () => new Response('gone', { status: 500 })));
  await act(async () => { expect(await result.current.context.refresh?.()).toBeUndefined(); });
});
