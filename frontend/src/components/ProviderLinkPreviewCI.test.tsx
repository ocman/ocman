// @vitest-environment jsdom
import { notifyManager } from '@tanstack/react-query';
beforeEach(() => notifyManager.setScheduler(queueMicrotask));
import { act, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
// @ts-expect-error Vitest runs in Node; application types intentionally exclude Node globals.
import { readFileSync } from 'node:fs';
import { InlinePreviewStatus } from './InlinePreviewStatus';
import { ProviderPreview } from './ProviderLinkPreview';
import { CI_POLL_MS, cachePRChecks, clearPRChecksCache, getCachedPRChecks, prChecksCacheKey } from '../lib/prChecksCache';
import * as previews from '../lib/previews';
import { publishConfirmedMerge } from '../lib/forgeItemStatus';
import { queryClient } from '../lib/queryClient';

beforeEach(() => { vi.spyOn(previews, 'fetchPreviewPRStatus').mockResolvedValue({ mergeable: true, approved: false }); });
afterEach(() => { clearPRChecksCache(); vi.restoreAllMocks(); vi.unstubAllGlobals(); vi.useRealTimers(); });

const preview = {
  provider: 'forgejo:code.example', kind: 'pr', id: 'o/r#1', url: 'https://code.example/o/r/pulls/1',
  title: 'PR', state: 'ok' as const, headSha: 'abc123',
};
const key = prChecksCacheKey('code.example', 'o/r', 'abc123');
const done = { state: 'success', checks: [{ name: 'build', state: 'success' }] };
const response = (checks: unknown, stale = false) => ({ ok: true, json: async () => ({ previews: [{ state: 'ok', stale, checks }] }) });

it.each([
  ['Open', 'pending', false, 'rgb(255, 165, 0)', 'Checks running'],
  ['Open', 'failure', false, 'rgb(255, 0, 0)', 'Some checks failed'],
  ['Open', 'loading', false, 'rgb(128, 128, 128)', 'Loading checks…'],
  ['Open', 'unknown', false, 'rgb(0, 128, 0)', 'No CI status'],
  ['Open', 'success', true, 'rgb(0, 128, 0)', 'Failed to load checks'],
  ['Merged', 'pending', false, 'rgb(128, 0, 128)', 'Checks running'],
  ['Closed', 'pending', false, 'rgb(128, 128, 128)', 'Checks running'],
] as const)('colors a %s PR with %s checks and error=%s', async (status, state, error, color, label) => {
  vi.useFakeTimers();
  const style = document.createElement('style');
  const previewCSS: string = readFileSync('src/components/GitHubLinkPreview.css', 'utf8');
  const colors: Record<string, string> = { '--gh-green': 'green', '--yellow': 'orange', '--gh-red': 'red', '--text-dim': 'gray', '--mauve': 'purple' };
  style.textContent = previewCSS.replace(/var\((--[\w-]+)\)/g, (_value, token: string) => colors[token] ?? 'black');
  document.head.append(style);
  const fetch = vi.fn();
  if (error) fetch.mockRejectedValueOnce(new Error('offline'));
  else if (state === 'loading') fetch.mockReturnValueOnce(new Promise(() => {}));
  else fetch.mockResolvedValueOnce(response({ state, checks: [{ name: 'build', state }] }));
  fetch.mockResolvedValue(response(done));
  vi.stubGlobal('fetch', fetch);
  try {
    render(<ProviderPreview providers={[]} preview={{ ...preview, status, checks: status === 'Merged' ? { state, checks: [{ name: 'build', state }] } : undefined }} />);
    await act(async () => { await vi.advanceTimersByTimeAsync(0); });
    expect(screen.getByLabelText(label)).toBeInTheDocument();
    const card = screen.getByTestId('provider-preview-card');
    const icon = card.querySelector('.gh-preview__icon')!;
    expect(getComputedStyle(card).borderLeftColor).toBe(color);
    expect(getComputedStyle(icon).color).toBe(color);
    if (status === 'Closed') {
      render(<ProviderPreview providers={[]} preview={{ ...preview, id: 'o/r#2', url: 'https://code.example/o/r/issues/2', kind: 'issue', status }} />);
      const issue = screen.getAllByTestId('provider-preview-card')[1];
      expect(getComputedStyle(issue).borderLeftColor).toBe('rgb(255, 0, 0)');
    }
    if (status === 'Merged') {
      await act(async () => { await vi.advanceTimersByTimeAsync(CI_POLL_MS); });
      expect(fetch).not.toHaveBeenCalled();
    } else if (state === 'pending' || error) {
      await act(async () => { await vi.advanceTimersByTimeAsync(CI_POLL_MS); });
      expect(screen.getByLabelText('All checks passed')).toBeInTheDocument();
      const settledColor = status === 'Open' ? 'rgb(0, 128, 0)' : color;
      expect(getComputedStyle(card).borderLeftColor).toBe(settledColor);
      expect(getComputedStyle(icon).color).toBe(settledColor);
    }
  } finally {
    style.remove();
  }
});

it.each(['Open', 'Draft'])('keeps the inline %s badge and card badge neutral until checks arrive', async (status) => {
  let finish!: (value: unknown) => void;
  vi.stubGlobal('fetch', vi.fn().mockReturnValue(new Promise(resolve => { finish = resolve; })));
  const current = { ...preview, status };
  render(<><InlinePreviewStatus preview={current} /><ProviderPreview providers={[]} preview={current} /></>);
  const loading = screen.getAllByRole('img', { name: `PR status: ${status}, Loading checks` });
  expect(loading.map(badge => badge.dataset.prTone)).toEqual(['unverified', 'unverified']);
  await act(async () => {});
  await act(async () => finish(response({ state: 'failure', checks: [{ name: 'build', state: 'failure' }] })));
  const failed = await screen.findAllByRole('img', { name: new RegExp(`${status}, Some checks failed`) });
  expect(failed.map(badge => badge.dataset.prTone)).toEqual(['failure', 'failure']);
});

it.each([
  ['Open', 'success'], ['Open', 'error'], ['Draft', 'success'], ['Draft', 'error'],
])('keeps stale %s conversation badges and the card accent neutral after checks settle with %s', async (status, result) => {
  const fetch = vi.fn();
  if (result === 'error') fetch.mockRejectedValue(new Error('offline'));
  else fetch.mockResolvedValue(response(done));
  vi.stubGlobal('fetch', fetch);
  const views = (stale: boolean) => {
    const current = { ...preview, status, stale };
    return <><InlinePreviewStatus preview={current} /><ProviderPreview providers={[]} preview={current} /></>;
  };
  const { rerender } = render(views(true));
  const settled = await screen.findByLabelText(result === 'error' ? 'Failed to load checks' : 'All checks passed');
  const badges = () => screen.getAllByRole('img', { name: new RegExp(`PR status: ${status}`) });
  expect(badges().map(badge => badge.dataset.prTone)).toEqual(['unverified', 'unverified']);
  for (const badge of badges()) expect(badge).toHaveAccessibleName(/Last known/);
  expect(settled).toHaveAttribute('data-ci-state', 'unverified');

  rerender(views(false));
  expect(badges().map(badge => badge.dataset.prTone)).toEqual([status.toLowerCase(), status.toLowerCase()]);
  expect(settled).toHaveAttribute('data-ci-state', result === 'error' ? 'unknown' : 'success');
});

it('marks a stale GitLab link as last known', () => {
  render(<InlinePreviewStatus preview={{ ...preview, provider: 'gitlab:code.example', status: 'Open', stale: true }} />);
  expect(screen.getByRole('img', { name: 'PR status: Open, Last known' })).toHaveAttribute('data-pr-tone', 'unverified');
});

it('shows a confirmed merge as current on stale previews', async () => {
  vi.stubGlobal('fetch', vi.fn().mockReturnValue(new Promise(() => {})));
  const current = { ...preview, id: 'o/r#77', url: 'https://code.example/o/r/pulls/77', status: 'Open', stale: true };
  render(<><InlinePreviewStatus preview={current} /><ProviderPreview providers={[]} preview={current} /></>);
  expect(screen.getAllByRole('img', { name: /Last known/ })).toHaveLength(2);
  await act(async () => publishConfirmedMerge(queryClient, { host: 'code.example', repo: 'o/r', number: 77 }));
  const badges = screen.getAllByRole('img', { name: /PR status: Merged/ });
  expect(badges.map(badge => badge.dataset.prTone)).toEqual(['merged', 'merged']);
  for (const badge of badges) expect(badge).not.toHaveAccessibleName(/Last known/);
});

it('does not settle rate-limited stale checks and retries errors', async () => {
  vi.useFakeTimers();
  const fetch = vi.fn().mockResolvedValueOnce(response(done, true)).mockRejectedValueOnce(new Error('offline')).mockResolvedValue(response(done));
  vi.stubGlobal('fetch', fetch);
  render(<ProviderPreview providers={[]} preview={preview} />);
  await act(async () => { await vi.advanceTimersByTimeAsync(0); });
  expect(getCachedPRChecks(key)).toBeUndefined();
  expect(screen.getByLabelText('Failed to load checks')).toBeInTheDocument();
  await act(async () => { await vi.advanceTimersByTimeAsync(CI_POLL_MS); });
  expect(getCachedPRChecks(key)).toBeUndefined();
  await act(async () => { await vi.advanceTimersByTimeAsync(CI_POLL_MS * 2); });
  expect(getCachedPRChecks(key)).toEqual(done);
});

it('never reads checks for inaccessible cards or issues', () => {
  const fetch = vi.fn();
  vi.stubGlobal('fetch', fetch);
  const { rerender } = render(<ProviderPreview providers={[]} preview={{ ...preview, state: 'denied' }} />);
  expect(screen.queryByLabelText('No CI status')).toBeNull();
  rerender(<ProviderPreview providers={[]} preview={{ ...preview, kind: 'issue' }} />);
  expect(screen.queryByLabelText('No CI status')).toBeNull();
  expect(fetch).not.toHaveBeenCalled();
});

it('renders nullable empty provider checks as normal unknown CI', async () => {
  vi.useFakeTimers();
  const fetch = vi.fn().mockResolvedValue(response({ state: 'unknown', checks: null }));
  vi.stubGlobal('fetch', fetch);
  render(<ProviderPreview providers={[]} preview={preview} />);
  await act(async () => { await vi.advanceTimersByTimeAsync(0); });
  expect(screen.getByLabelText('No CI status')).toBeInTheDocument();
  expect(screen.queryByLabelText('Failed to load checks')).toBeNull();
});

it('revalidates settled results across visibility and request-key changes', async () => {
  let onVisible: (entries: { isIntersecting: boolean }[]) => void = () => {};
  vi.stubGlobal('IntersectionObserver', class {
    constructor(callback: typeof onVisible) { onVisible = callback; }
    observe() {}
    disconnect() {}
  });
  const settled = { state: 'success' as const, checks: [{ name: 'build', state: 'success' as const }] };
  cachePRChecks(key, settled);
  const fetch = vi.fn().mockResolvedValue(response(settled));
  vi.stubGlobal('fetch', fetch);
  const { rerender } = render(<ProviderPreview providers={[]} preview={preview} />);
  await act(async () => onVisible([{ isIntersecting: true }]));
  expect(fetch).toHaveBeenCalledTimes(1);
  await act(async () => clearPRChecksCache());
  expect(fetch).toHaveBeenCalledTimes(2);
  await act(async () => onVisible([{ isIntersecting: false }]));
  await act(async () => onVisible([{ isIntersecting: true }]));
  expect(fetch).toHaveBeenCalledTimes(3);
  cachePRChecks(prChecksCacheKey('code.example', 'o/r', 'def456'), settled);
  rerender(<ProviderPreview providers={[]} preview={{ ...preview, headSha: 'def456' }} />);
  await screen.findByLabelText('All checks passed');
  expect(fetch).toHaveBeenCalledTimes(4);
});

it('holds an offscreen refresh until a visible request succeeds, including after an abort', async () => {
  let onVisible: (entries: { isIntersecting: boolean }[]) => void = () => {};
  vi.stubGlobal('IntersectionObserver', class {
    constructor(callback: typeof onVisible) { onVisible = callback; }
    observe() {}
    disconnect() {}
  });
  const fetch = vi.fn().mockImplementationOnce(() => new Promise(() => {})).mockResolvedValue(response(done));
  vi.stubGlobal('fetch', fetch);
  render(<ProviderPreview providers={[]} preview={preview} />);
  await act(async () => clearPRChecksCache());
  expect(fetch).not.toHaveBeenCalled();
  await act(async () => onVisible([{ isIntersecting: true }]));
  expect(JSON.parse(fetch.mock.calls[0][1].body).refreshChecks).toBe(true);
  await act(async () => onVisible([{ isIntersecting: false }]));
  expect(fetch.mock.calls[0][1].signal.aborted).toBe(true);
  await act(async () => onVisible([{ isIntersecting: true }]));
  expect(JSON.parse(fetch.mock.calls[1][1].body).refreshChecks).toBe(true);
  expect(screen.getByLabelText('All checks passed')).toBeInTheDocument();
});

