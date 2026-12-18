// @vitest-environment jsdom
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { fetchJSON } from '../../lib/api.requests';
import { formatUptime, MACHINES_POLL_MS, memoryPercent, type Machine, type MachineStats } from '../../lib/machines';
import { useUiStore } from '../../lib/uiStore';
import { renderWithQuery } from '../../test/renderWithQuery';
import { SidebarMachines } from './SidebarMachines';

vi.mock('../../lib/api.requests', async (original) => ({
  ...await original<typeof import('../../lib/api.requests')>(), fetchJSON: vi.fn(),
}));

const GIB = 1024 ** 3;
const now = Date.now();
const machines: Machine[] = [
  { key: 'local', remoteId: 'local', name: 'dries-mbp', local: true, online: true, stats: {
    timestamp: now, hostname: 'dries-mbp', cpuPercent: 12.4, memoryUsed: 21.4 * GIB, memoryTotal: 36 * GIB,
  } },
  { key: 'remote-1', remoteId: 'r-fractal', name: 'fractal', online: true, stats: {
    timestamp: now, hostname: 'fractal', os: 'arch', uptimeSeconds: 12 * 86_400, cpuPercent: 34, cores: 16, load: [5.42, 4.8, 4.11],
    memoryUsed: 13.1 * GIB, memoryTotal: 32 * GIB, memoryAvailable: 18.9 * GIB, swapUsed: 0.4 * GIB, swapTotal: 8 * GIB,
  } },
  { key: 'remote-2', remoteId: 'r-build', name: 'buildbox', online: true, stats: {
    timestamp: now, hostname: 'buildbox', cpuPercent: 93, memoryUsed: 60 * GIB, memoryTotal: 64 * GIB,
  } },
  { key: 'remote-3', remoteId: 'r-odd', name: 'oldbox', online: true, error: 'unsupported' },
  { key: 'remote-4', remoteId: 'r-pi', name: 'pi-lab', online: false, lastSeen: now - 3 * 3_600_000 },
];

function Location() {
  return <span aria-label="Location">{useLocation().search}</span>;
}

function renderSidebar(visible?: boolean) {
  const tree = (shown?: boolean) => <MemoryRouter><SidebarMachines visible={shown} /><Location /></MemoryRouter>;
  const rendered = renderWithQuery(tree(visible));
  return { ...rendered, setVisible: (shown: boolean) => rendered.rerender(tree(shown)) };
}

async function renderMachinesWithClient(rows = machines) {
  vi.mocked(fetchJSON).mockResolvedValue(rows);
  const rendered = renderSidebar();
  await screen.findByRole('button', { name: /dries-mbp/ });
  return rendered;
}

async function renderMachines(rows = machines) {
  await renderMachinesWithClient(rows);
}

beforeEach(() => useUiStore.setState({ showOfflineMachines: false }));
afterEach(() => vi.clearAllMocks());

describe('SidebarMachines', () => {
  it('shows one line per online machine with CPU percent and memory in gigabytes', async () => {
    await renderMachines();
    expect(fetchJSON).toHaveBeenCalledWith('/api/machines', expect.anything());
    const row = screen.getByRole('button', { name: 'dries-mbp: CPU 12%, memory 21.4 of 36.0 GB' });
    expect(row).toHaveTextContent('12%');
    expect(row).toHaveTextContent('21.4G');
    expect(screen.queryByRole('button', { name: /pi-lab/ })).toBeNull();
    expect(screen.getByRole('button', { name: /oldbox: usage unavailable/ })).toHaveTextContent('unavailable');
  });

  it('tints usage at or above the high threshold', async () => {
    await renderMachines();
    const busy = screen.getByRole('button', { name: /buildbox/ });
    expect(busy.querySelectorAll('.sidebar-machine-usage.high')).toHaveLength(2);
    const calm = screen.getByRole('button', { name: /dries-mbp/ });
    expect(calm.querySelectorAll('.sidebar-machine-usage.high')).toHaveLength(0);
  });

  it('toggles offline machines from the disclosure and remembers it', async () => {
    await renderMachines();
    fireEvent.click(screen.getByRole('button', { name: '+1 offline' }));
    const offline = screen.getByRole('button', { name: 'pi-lab: offline' });
    expect(offline).toHaveTextContent('3h ago');
    const disclosure = screen.getByRole('button', { name: 'Hide offline' });
    expect(disclosure).toHaveAttribute('aria-expanded', 'true');
    expect(useUiStore.getState().showOfflineMachines).toBe(true);

    fireEvent.click(disclosure);
    expect(screen.queryByRole('button', { name: /pi-lab/ })).toBeNull();
    expect(screen.getByRole('button', { name: '+1 offline' })).toHaveAttribute('aria-expanded', 'false');
    expect(useUiStore.getState().showOfflineMachines).toBe(false);
  });

  it('opens the selected online remote without toggling offline rows', async () => {
    useUiStore.setState({ showOfflineMachines: true });
    await renderMachines();
    fireEvent.click(screen.getByRole('button', { name: /fractal/ }));
    expect(screen.getByLabelText('Location')).toHaveTextContent('?activity=resources&resourceMachine=r-fractal');
    expect(useUiStore.getState().showOfflineMachines).toBe(true);
  });

  it('shows offline details rather than opening another machine with the same remote ID', async () => {
    useUiStore.setState({ showOfflineMachines: true });
    await renderMachines(machines.map((machine) => machine.online ? machine : { ...machine, remoteId: 'r-fractal' }));
    const offline = screen.getByRole('button', { name: 'pi-lab: offline' });
    fireEvent.click(offline);
    const dialog = within(screen.getByRole('dialog', { name: 'pi-lab' }));
    expect(dialog.getByText('Offline')).toBeVisible();
    expect(screen.getByLabelText('Location')).toBeEmptyDOMElement();
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(offline).toHaveFocus();
  });

  it('shows an unavailable state with Retry when the first load fails', async () => {
    vi.mocked(fetchJSON).mockRejectedValueOnce(new Error('boom'));
    renderSidebar();
    expect(await screen.findByRole('alert')).toHaveTextContent('Machine usage unavailable');
    vi.mocked(fetchJSON).mockResolvedValue(machines);
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByRole('button', { name: /dries-mbp/ })).toBeInTheDocument();
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('keeps the last readings with a stale warning when a refresh fails', async () => {
    const { client } = await renderMachinesWithClient();
    vi.mocked(fetchJSON).mockRejectedValueOnce(new Error('boom'));
    await act(async () => { await client.refetchQueries({ queryKey: ['machines'] }); });
    expect(await screen.findByRole('status')).toHaveTextContent('Machine usage may be out of date');
    expect(screen.getByRole('button', { name: /dries-mbp/ })).toBeInTheDocument();
  });

  it('pauses polling while the phone drawer is closed and resumes when it reopens', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      vi.mocked(fetchJSON).mockResolvedValue(machines);
      const { setVisible } = renderSidebar(true);
      await screen.findByRole('button', { name: /dries-mbp/ });
      expect(fetchJSON).toHaveBeenCalledTimes(1);
      await act(async () => { await vi.advanceTimersByTimeAsync(MACHINES_POLL_MS); });
      expect(fetchJSON).toHaveBeenCalledTimes(2);

      setVisible(false);
      await act(async () => { await vi.advanceTimersByTimeAsync(3 * MACHINES_POLL_MS); });
      expect(fetchJSON).toHaveBeenCalledTimes(2);

      setVisible(true);
      await waitFor(() => expect(fetchJSON).toHaveBeenCalledTimes(3));
      await act(async () => { await vi.advanceTimersByTimeAsync(MACHINES_POLL_MS); });
      expect(fetchJSON).toHaveBeenCalledTimes(4);
    } finally {
      vi.useRealTimers();
    }
  });

  it('does not poll while the sidebar is hidden', async () => {
    vi.mocked(fetchJSON).mockResolvedValue(machines);
    renderSidebar(false);
    await act(async () => {});
    expect(fetchJSON).not.toHaveBeenCalled();
  });

  it('shows detailed usage on hover or focus', async () => {
    await renderMachines();
    act(() => screen.getByRole('button', { name: /fractal/ }).focus());
    const card = within(await screen.findByRole('tooltip'));
    for (const text of ['arch · up 12d', '34% of 16 cores', '5.42 · 4.80 · 4.11', '13.1 / 32.0 GB (41%)', '18.9 GB', '0.4 / 8.0 GB']) {
      expect(card.getAllByText(text).length).toBeGreaterThan(0);
    }
    expect(card.queryByText('ocman')).toBeNull();
  });

  it('explains missing usage in the hover card', async () => {
    useUiStore.setState({ showOfflineMachines: true });
    await renderMachines();
    act(() => screen.getByRole('button', { name: 'pi-lab: offline' }).focus());
    const card = within(await screen.findByRole('tooltip'));
    expect(card.getAllByText('Offline').length).toBeGreaterThan(0);
    expect(card.getAllByText('Last seen').length).toBeGreaterThan(0);
  });

  it('leaves background tasks to the Activity modal instead of a sidebar link', async () => {
    await renderMachines();
    expect(screen.queryByRole('button', { name: 'Background tasks' })).toBeNull();
  });

  it('renders nothing before machines load or when none are reported', async () => {
    vi.mocked(fetchJSON).mockResolvedValue([]);
    renderSidebar();
    await act(async () => {});
    expect(screen.queryByRole('region', { name: 'Machines' })).not.toBeInTheDocument();
  });
});

describe('formatUptime', () => {
  it('uses the largest whole unit', () => {
    expect(formatUptime(2 * 86_400 + 5)).toBe('2d');
    expect(formatUptime(5 * 3_600)).toBe('5h');
    expect(formatUptime(42 * 60)).toBe('42m');
    expect(formatUptime(10)).toBe('1m');
  });

  it('treats an unknown memory total as empty', () => {
    expect(memoryPercent({ memoryUsed: 5, memoryTotal: 0 } as MachineStats)).toBe(0);
  });
});
