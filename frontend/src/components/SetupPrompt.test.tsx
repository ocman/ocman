// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { SetupPrompt, SetupStatus } from './SetupPrompt';
import type { DoctorCheck, DoctorReport } from '../lib/api.types';

const mocks = vi.hoisted(() => ({ getDoctor: vi.fn() }));
vi.mock('../lib/api', () => ({ api: { getDoctor: mocks.getDoctor } }));

const store = vi.hoisted(() => new Map<string, string>());
beforeEach(() => {
  vi.stubGlobal('localStorage', {
    getItem: (k: string) => store.get(k) ?? null,
    setItem: (k: string, v: string) => { store.set(k, String(v)); },
    removeItem: (k: string) => { store.delete(k); },
    clear: () => { store.clear(); },
  });
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
  store.clear();
});

function check(id: string, over: Partial<DoctorCheck> = {}): DoctorCheck {
  return { id, label: id, required: false, ok: true, detail: '', hint: '', ...over };
}

function report(...checks: DoctorCheck[]): DoctorReport {
  return { checks, logPath: '/tmp/ocman.log' };
}

function renderPrompt() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={client}><SetupPrompt><p>Platform setup</p></SetupPrompt><SetupStatus /></QueryClientProvider>);
}

describe('SetupPrompt', () => {
  it('retries an initial doctor failure and opens platform setup', async () => {
    mocks.getDoctor.mockRejectedValueOnce(new Error('Service unavailable')).mockResolvedValue(report());
    renderPrompt();
    expect(await screen.findByText('Could not check setup')).toBeVisible();
    expect(await screen.findByText('Platform setup', {}, { timeout: 5000 })).toBeVisible();
  });

  it('blocks with a panel when a required check fails, and re-checks', async () => {
    mocks.getDoctor.mockResolvedValueOnce(report(
      check('tmux', { required: true, ok: false, hint: 'brew install tmux' }),
      check('node', { required: true, ok: false, label: 'Node.js' }),
    ));
    renderPrompt();
    const panel = await screen.findByTestId('setup-panel');
    expect(panel.textContent).toContain('Node.js');
    expect(panel.textContent).toContain('brew install tmux');
    expect(panel.textContent).toContain('restart Ocman');
    expect(panel.textContent).toContain('/tmp/ocman.log');
    expect(screen.queryByText('Platform setup')).toBeNull();
    expect(screen.getByTestId('setup-recheck')).toHaveClass('oc-button');

    let resolveCheck!: (value: DoctorReport) => void;
    mocks.getDoctor.mockImplementationOnce(() => new Promise<DoctorReport>(resolve => { resolveCheck = resolve; }));
    fireEvent.click(screen.getByTestId('setup-recheck'));
    await waitFor(() => expect(screen.getByTestId('setup-recheck')).toBeDisabled());
    expect(screen.getByTestId('setup-recheck')).toHaveAttribute('aria-busy', 'true');
    fireEvent.click(screen.getByTestId('setup-recheck'));
    expect(mocks.getDoctor).toHaveBeenCalledTimes(2);
    resolveCheck(report(check('opencode-db', { required: true })));
    await waitFor(() => expect(screen.queryByTestId('setup-panel')).toBeNull());
    expect(screen.getByText('Platform setup')).toBeVisible();
    expect(mocks.getDoctor).toHaveBeenCalledTimes(2);
  });

  it('reads a pending check again until it settles', async () => {
    mocks.getDoctor.mockResolvedValueOnce(report(check('codex-acp-version', { pending: true })))
      .mockResolvedValue(report(check('codex-acp-version', { ok: false, detail: 'The automatic upgrade failed' })));
    renderPrompt();
    expect(await screen.findByText('Platform setup')).toBeVisible();
    expect(screen.queryByTestId('setup-status-trigger')).toBeNull();
    expect(await screen.findByTestId('setup-status-trigger', {}, { timeout: 5000 })).toBeVisible();
    expect(mocks.getDoctor).toHaveBeenCalledTimes(2);
  });

  it('backs off while a pending check cannot be read again', async () => {
    vi.useFakeTimers();
    try {
      mocks.getDoctor.mockResolvedValueOnce(report(check('codex-acp-version', { pending: true })))
        .mockRejectedValueOnce(new Error('Service unavailable'))
        .mockRejectedValueOnce(new Error('Service unavailable'))
        .mockRejectedValueOnce(new Error('Service unavailable'))
        .mockResolvedValue(report(check('codex-acp-version', { ok: false, detail: 'The automatic upgrade failed' })));
      renderPrompt();
      const wait = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
      await wait(100);
      for (const [calls, interval] of [[1, 2000], [2, 2000], [3, 4000], [4, 8000]]) {
        expect(mocks.getDoctor).toHaveBeenCalledTimes(calls);
        await wait(interval - 200);
        expect(mocks.getDoctor).toHaveBeenCalledTimes(calls);
        await wait(200);
      }
      expect(mocks.getDoctor).toHaveBeenCalledTimes(5);
      expect(screen.getByTestId('setup-status-trigger')).toBeVisible();
      await wait(60_000);
      expect(mocks.getDoctor).toHaveBeenCalledTimes(5);
    } finally {
      vi.useRealTimers();
    }
  });

  it('shows a header chip that opens unlocks, hint and PATH note', async () => {
    mocks.getDoctor.mockResolvedValue(report(
      check('tmux', { ok: false, label: 'tmux', hint: 'brew install tmux' }),
      check('login-shell-path', { ok: false, label: 'Login shell PATH', detail: 'read login shell PATH: /bin/zsh timed out after 10s' }),
    ));
    renderPrompt();
    const chip = await screen.findByRole('button', { name: 'Optional setup: 2 checks need attention' });
    // Optional checks take no page space and are not announced as errors.
    expect(screen.queryByTestId('setup-banner')).toBeNull();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(chip).toHaveAttribute('aria-expanded', 'false');
    fireEvent.click(chip);
    expect(chip).toHaveAttribute('aria-expanded', 'true');
    const banner = screen.getByRole('dialog', { name: 'Optional setup' });
    expect(banner.textContent).toContain('ocman works without these');
    expect(banner.textContent).toContain('brew install tmux');
    expect(banner.textContent).toContain('unlocks launching managed sessions');
    expect(banner.textContent).toContain('minimal PATH');
    expect(banner.textContent).toContain('timed out after 10s');
    expect(screen.queryByTestId('setup-panel')).toBeNull();
    fireEvent.click(screen.getByTestId('setup-recheck'));
    await waitFor(() => expect(mocks.getDoctor).toHaveBeenCalledTimes(2));
    fireEvent.click(chip);
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('keeps the dashboard available when only OpenCode lacks a database', async () => {
    mocks.getDoctor.mockResolvedValue(report(check('opencode-db', {
      ok: false, label: 'OpenCode database', detail: 'OpenCode database has no OpenCode schema', hint: 'Run OpenCode once',
    })));
    renderPrompt();
    const chip = await screen.findByRole('button', { name: 'Optional setup: 1 check needs attention' });
    expect(screen.queryByTestId('setup-panel')).toBeNull();
    fireEvent.click(chip);
    expect(screen.getByRole('dialog', { name: 'Optional setup' }).textContent).toContain('OpenCode history import and live actions');
  });

  it('labels a single check in the singular', async () => {
    mocks.getDoctor.mockResolvedValue(report(check('mcp-listener', { ok: false, label: 'MCP listener' })));
    renderPrompt();
    expect(await screen.findByRole('button', { name: 'Optional setup: 1 check needs attention' })).toBeTruthy();
  });

  it('persists hiding per failing set and re-shows for a newly missing tool', async () => {
    mocks.getDoctor.mockResolvedValue(report(check('tmux', { ok: false }), check('mcp-listener', { ok: false })));
    const first = renderPrompt();
    fireEvent.click(await screen.findByTestId('setup-status-trigger'));
    fireEvent.click(screen.getByRole('button', { name: 'Hide until something changes' }));
    expect(screen.queryByTestId('setup-status-trigger')).toBeNull();
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(store.get('ocman.setup-banner-dismissed')).toBe('mcp-listener,tmux');
    first.unmount();

    const second = renderPrompt();
    await waitFor(() => expect(mocks.getDoctor).toHaveBeenCalledTimes(2));
    expect(screen.queryByTestId('setup-status-trigger')).toBeNull();
    second.unmount();

    mocks.getDoctor.mockResolvedValue(report(
      check('tmux', { ok: false }), check('mcp-listener', { ok: false }), check('login-shell-path', { ok: false }),
    ));
    renderPrompt();
    expect(await screen.findByTestId('setup-status-trigger')).toBeTruthy();
  });
});
