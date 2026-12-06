// @vitest-environment jsdom
import { notifyManager } from '@tanstack/react-query';
beforeEach(() => notifyManager.setScheduler(queueMicrotask));
import { act, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
// @ts-expect-error Vitest runs in Node; application types intentionally exclude Node globals.
import { readFileSync } from 'node:fs';
import { ProviderPreview } from './ProviderLinkPreview';
import { CI_POLL_MS, cachePRChecks, clearPRChecksCache, getCachedPRChecks, prChecksCacheKey } from '../lib/prChecksCache';
import { PreviewOwnerContext } from '../lib/previews';
import * as previews from '../lib/previews';

beforeEach(() => { vi.spyOn(previews, 'fetchPreviewPRStatus').mockResolvedValue({ mergeable: true, approved: false }); });
afterEach(() => { clearPRChecksCache(); vi.restoreAllMocks(); vi.unstubAllGlobals(); vi.useRealTimers(); });

it('revalidates a conversation PR even when the sidebar SHA cache is settled', async () => {
  const fetch = vi.fn().mockResolvedValue(response(done));
  vi.stubGlobal('fetch', fetch);
  cachePRChecks(prChecksCacheKey('github.com', 'o/r', 'abc123'), {
    state: 'success', checks: [{ name: 'build', state: 'success' }],
  });
  render(<ProviderPreview providers={[]} preview={{
    provider: 'github', kind: 'pr', id: 'o/r#1', url: 'https://github.com/o/r/pull/1',
    title: 'Cached PR', state: 'ok', headSha: 'abc123',
  }} />);
  await waitFor(() => expect(screen.getByLabelText('All checks passed')).toBeInTheDocument());
  expect(fetch).toHaveBeenCalledOnce();
  expect(JSON.parse(fetch.mock.calls[0][1].body).refreshChecks).toBe(true);
});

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

it('polls unfinished checks on the conversation owner and fills the sidebar cache once settled', async () => {
  vi.useFakeTimers();
  const fetch = vi.fn()
    .mockResolvedValueOnce(response({ state: 'failure', checks: [{ name: 'build', state: 'failure' }, { name: 'test', state: 'pending' }] }))
    .mockResolvedValue(response(done));
  vi.stubGlobal('fetch', fetch);
  render(<PreviewOwnerContext.Provider value="r1"><ProviderPreview providers={[]} preview={preview} /></PreviewOwnerContext.Provider>);
  await act(async () => { await vi.advanceTimersByTimeAsync(0); });
  expect(screen.getByLabelText('Some checks failed')).toBeInTheDocument();
  expect(getCachedPRChecks(key)).toBeUndefined();
  expect(fetch.mock.calls[0][0]).toBe('/api/previews/resolve?remoteId=r1');
  expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({ text: preview.url, checksSha: 'abc123', refreshChecks: true });
  await act(async () => { await vi.advanceTimersByTimeAsync(5_000); });
  expect(screen.getByLabelText('All checks passed')).toBeInTheDocument();
  // Polling reuses the server cache after the initial render revalidation.
  expect(JSON.parse(fetch.mock.calls[1][1].body).refreshChecks).toBeFalsy();
  expect(getCachedPRChecks(key)).toEqual(done);
  await act(async () => { await vi.advanceTimersByTimeAsync(CI_POLL_MS); });
  expect(fetch).toHaveBeenCalledTimes(2);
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

it('fetches only while the preview is visible and aborts when it leaves the viewport', async () => {
  let onVisible: (entries: { isIntersecting: boolean }[]) => void = () => {};
  const disconnect = vi.fn();
  vi.stubGlobal('IntersectionObserver', class {
    constructor(callback: typeof onVisible) { onVisible = callback; }
    observe() {}
    disconnect = disconnect;
  });
  const fetch = vi.fn().mockImplementation(() => new Promise(() => {}));
  vi.stubGlobal('fetch', fetch);
  const { unmount } = render(<ProviderPreview providers={[]} preview={preview} />);
  expect(fetch).not.toHaveBeenCalled();
  await act(async () => onVisible([{ isIntersecting: true }]));
  expect(fetch).toHaveBeenCalledTimes(1);
  await act(async () => onVisible([{ isIntersecting: false }]));
  expect(fetch.mock.calls[0][1].signal.aborted).toBe(true);
  unmount();
  expect(disconnect).toHaveBeenCalled();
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

it('refreshes a mounted conversation card when the sidebar clears the cache', async () => {
  cachePRChecks(key, { state: 'success', checks: [{ name: 'build', state: 'success' }] });
  const fetch = vi.fn().mockResolvedValueOnce(response(done)).mockResolvedValue(response({ state: 'failure', checks: [{ name: 'build', state: 'failure' }] }));
  vi.stubGlobal('fetch', fetch);
  render(<ProviderPreview providers={[]} preview={preview} />);
  await screen.findByLabelText('All checks passed');
  expect(fetch).toHaveBeenCalledOnce();
  await act(async () => clearPRChecksCache());
  expect(await screen.findByLabelText('Some checks failed')).toBeInTheDocument();
  expect(fetch).toHaveBeenCalledTimes(2);
  expect(JSON.parse(fetch.mock.calls[1][1].body).refreshChecks).toBe(true);
});

it.each([false, true])('shows loading and a failed refresh (cached success: %s)', async (cached) => {
  if (cached) cachePRChecks(key, { state: 'success', checks: [{ name: 'build', state: 'success' }] });
  let reject: (error: Error) => void = () => {};
  const fetch = vi.fn().mockImplementation(() => new Promise((_, fail) => { reject = fail; }));
  vi.stubGlobal('fetch', fetch);
  render(<ProviderPreview providers={[]} preview={preview} />);
  await waitFor(() => expect(fetch).toHaveBeenCalledOnce());
  expect(await screen.findByLabelText('Loading checks…')).toBeInTheDocument();
  await act(async () => reject(new Error('offline')));
  expect(await screen.findByLabelText('Failed to load checks')).toBeInTheDocument();
  expect(screen.queryByLabelText('All checks passed')).toBeNull();
});

it('bypasses the server cache on render, but not while polling', async () => {
  vi.useFakeTimers();
  cachePRChecks(key, { state: 'success', checks: [{ name: 'build', state: 'success' }] });
  const fetch = vi.fn().mockResolvedValue(response({ state: 'pending', checks: [{ name: 'build', state: 'pending' }] }));
  vi.stubGlobal('fetch', fetch);
  render(<ProviderPreview providers={[]} preview={preview} />);
  await act(async () => {});
  expect(JSON.parse(fetch.mock.calls[0][1].body).refreshChecks).toBe(true);
  await act(async () => { await vi.advanceTimersByTimeAsync(CI_POLL_MS); });
  expect(JSON.parse(fetch.mock.calls[1][1].body).refreshChecks).toBeFalsy();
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

it('refreshes metadata when a card reappears, but not on duplicate intersection notifications', async () => {
  let onVisible: (entries: { isIntersecting: boolean }[]) => void = () => {};
  vi.stubGlobal('IntersectionObserver', class {
    constructor(callback: typeof onVisible) { onVisible = callback; }
    observe() {}
    disconnect() {}
  });
  vi.spyOn(previews, 'fetchPreviewChecks').mockResolvedValue({ state: 'success', checks: [{ name: 'build', state: 'success' }] });
  const refresh = vi.fn();
  render(<ProviderPreview providers={[]} preview={preview} onReappear={refresh} />);
  await act(async () => onVisible([{ isIntersecting: true }]));
  await act(async () => onVisible([{ isIntersecting: true }]));
  expect(refresh).not.toHaveBeenCalled();
  await act(async () => onVisible([{ isIntersecting: false }]));
  await act(async () => onVisible([{ isIntersecting: true }]));
  expect(refresh).toHaveBeenCalledOnce();
  expect(previews.fetchPreviewChecks).toHaveBeenCalledTimes(2);
  expect(previews.fetchPreviewPRStatus).toHaveBeenCalledTimes(2);
});
