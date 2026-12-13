// @vitest-environment jsdom
import { act, fireEvent, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fetchJSON } from '../../lib/api.requests';
import { formatUptime, memoryPercent, type Machine, type MachineStats } from '../../lib/machines';
import { useUiStore } from '../../lib/uiStore';
import { renderWithQuery } from '../../test/renderWithQuery';
import { SidebarMachines } from './SidebarMachines';

vi.mock('../../lib/api.requests', async (original) => ({
  ...await original<typeof import('../../lib/api.requests')>(), fetchJSON: vi.fn(),
}));

const GIB = 1024 ** 3;
const now = Date.now();
const machines: Machine[] = [
  { remoteId: 'local', name: 'dries-mbp', local: true, online: true, stats: {
    timestamp: now, hostname: 'dries-mbp', cpuPercent: 12.4, memoryUsed: 21.4 * GIB, memoryTotal: 36 * GIB,
  } },
  { remoteId: 'r-fractal', name: 'fractal', online: true, stats: {
    timestamp: now, hostname: 'fractal', os: 'arch', uptimeSeconds: 12 * 86_400, cpuPercent: 34, cores: 16, load: [5.42, 4.8, 4.11],
    memoryUsed: 13.1 * GIB, memoryTotal: 32 * GIB, memoryAvailable: 18.9 * GIB, swapUsed: 0.4 * GIB, swapTotal: 8 * GIB,
    managed: { cpuPercent: 9, memoryBytes: 2.3 * GIB, processes: 6 },
  } },
  { remoteId: 'r-build', name: 'buildbox', online: true, stats: {
    timestamp: now, hostname: 'buildbox', cpuPercent: 93, memoryUsed: 60 * GIB, memoryTotal: 64 * GIB,
  } },
  { remoteId: 'r-odd', name: 'oldbox', online: true, error: 'unsupported' },
  { remoteId: 'r-pi', name: 'pi-lab', online: false, lastSeen: now - 3 * 3_600_000 },
];

async function renderMachines(rows = machines) {
  vi.mocked(fetchJSON).mockResolvedValue(rows);
  renderWithQuery(<SidebarMachines />);
  await screen.findByTestId('sidebar-machines');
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

  it('toggles offline machines from anywhere in the section and remembers it', async () => {
    await renderMachines();
    fireEvent.click(screen.getByRole('button', { name: '+1 offline' }));
    const offline = screen.getByRole('button', { name: 'pi-lab: offline' });
    expect(offline).toHaveTextContent('3h ago');
    expect(offline).toHaveAttribute('aria-pressed', 'true');
    expect(screen.queryByRole('button', { name: '+1 offline' })).toBeNull();
    expect(useUiStore.getState().showOfflineMachines).toBe(true);

    fireEvent.click(screen.getByRole('button', { name: /fractal/ }));
    expect(screen.queryByRole('button', { name: /pi-lab/ })).toBeNull();
    expect(useUiStore.getState().showOfflineMachines).toBe(false);
  });

  it('shows detailed usage on hover or focus', async () => {
    await renderMachines();
    act(() => screen.getByRole('button', { name: /fractal/ }).focus());
    const card = within(await screen.findByRole('tooltip'));
    for (const text of ['arch · up 12d', '34% of 16 cores', '5.42 · 4.80 · 4.11', '9% · 6 processes',
      '13.1 / 32.0 GB (41%)', '18.9 GB', '0.4 / 8.0 GB', '2.3 GB']) {
      expect(card.getAllByText(text).length).toBeGreaterThan(0);
    }
  });

  it('explains missing usage in the hover card', async () => {
    useUiStore.setState({ showOfflineMachines: true });
    await renderMachines();
    act(() => screen.getByRole('button', { name: 'pi-lab: offline' }).focus());
    const card = within(await screen.findByRole('tooltip'));
    expect(card.getAllByText('Offline').length).toBeGreaterThan(0);
    expect(card.getAllByText('Last seen').length).toBeGreaterThan(0);
  });

  it('renders nothing before machines load or when none are reported', async () => {
    vi.mocked(fetchJSON).mockResolvedValue([]);
    const { container } = renderWithQuery(<SidebarMachines />);
    await act(async () => {});
    expect(container).toBeEmptyDOMElement();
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
