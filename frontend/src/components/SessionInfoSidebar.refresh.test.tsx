// @vitest-environment jsdom
import { act } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { api } from '../lib/api';
import type { SessionInfo } from '../lib/api';
import { __handleSessionChangedForTests } from '../lib/useGlobalEvents';
import { DIRTY_REFRESH_MS } from '../lib/useSessionResourceQuery';
import { renderWithQuery } from '../test/renderWithQuery';
import { SessionInfoSidebar } from './SessionInfoSidebar';

vi.mock('../lib/useCapabilities', () => ({ usePlatformCapabilities: () => ({ sessionInfo: false }) }));
vi.mock('../lib/useGitInfo', () => ({ useGitInfo: () => ({ infos: {}, loading: false, error: null }) }));

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); });

const info = (cost: number) => ({ supported: false, context: { tokens: 0, cost, estCost: 0 } }) as unknown as SessionInfo;

it('folds a burst of session changes into one read and never aborts one in flight', async () => {
  const signals: AbortSignal[] = [];
  const finish: ((info: SessionInfo) => void)[] = [];
  vi.spyOn(api, 'sessionInfo').mockImplementation((_id, signal) => {
    signals.push(signal!);
    return new Promise((resolve) => finish.push(resolve));
  });
  const reads = () => ({ started: signals.length, aborted: signals.filter((signal) => signal.aborted).length });
  const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
  const burst = async () => {
    for (let i = 0; i < 3; i++) {
      act(() => __handleSessionChangedForTests(JSON.stringify({ sessionID: 's' })));
      await advance(20);
    }
    await advance(DIRTY_REFRESH_MS);
  };
  renderWithQuery(<MemoryRouter><SessionInfoSidebar sessionId="s" platformId="opencode" session={undefined} /></MemoryRouter>);
  await advance(0);
  await act(async () => finish[0](info(1)));
  expect(reads()).toEqual({ started: 1, aborted: 0 });

  await burst();
  expect(reads()).toEqual({ started: 2, aborted: 0 });
  // Changes during that read are caught by exactly one follow-up.
  await burst();
  expect(reads()).toEqual({ started: 2, aborted: 0 });
  await act(async () => finish[1](info(2)));
  await advance(DIRTY_REFRESH_MS * 2);
  expect(reads()).toEqual({ started: 3, aborted: 0 });
  await act(async () => finish[2](info(3)));
  await advance(DIRTY_REFRESH_MS * 2);
  expect(reads()).toEqual({ started: 3, aborted: 0 });
});
