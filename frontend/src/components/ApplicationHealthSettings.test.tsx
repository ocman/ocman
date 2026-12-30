// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { fireEvent, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { renderWithQuery } from '../test/renderWithQuery';
import { fetchJSON } from '../lib/api.requests';
import { useBackendStatus } from '../lib/backendStatus';
import { useDocumentVisible } from '../lib/usePanelVisible';
import { ApplicationHealthSettings } from './ApplicationHealthSettings';

vi.mock('../lib/api.requests', () => ({ fetchJSON: vi.fn(), postJSON: vi.fn() }));
vi.mock('../lib/usePanelVisible', () => ({ useDocumentVisible: vi.fn(() => true) }));

const backendHealth = vi.fn();

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(useDocumentVisible).mockReturnValue(true);
  useBackendStatus.setState({ unreachable: false, since: null, error: null });
  backendHealth.mockReset().mockResolvedValue(new Response(JSON.stringify({ state: 'ready', phase: 'Ready' })));
  vi.stubGlobal('fetch', backendHealth);
});
afterEach(() => vi.unstubAllGlobals());

const renderHealth = () =>
  renderWithQuery(
    <MemoryRouter>
      <ApplicationHealthSettings />
    </MemoryRouter>,
  );

it('keeps sibling settings mounted when the instance panel import fails', async () => {
  vi.mocked(fetchJSON).mockResolvedValue({ status: 'ready' });
  vi.doMock('../pages/dashboard/InstanceHealth', () => ({
    InstanceHealth() { throw new TypeError('Failed to fetch dynamically imported module: instance.js'); },
  }));
  const error = vi.spyOn(console, 'error').mockImplementation(() => {});
  try {
    renderHealth();
    const sibling = screen.getByText('Backend connection');
    fireEvent.click(screen.getByText(/Instance health · storage/));
    expect(await screen.findByRole('button', { name: 'Refresh page' })).toBeVisible();
    expect(screen.getByText('Backend connection')).toBe(sibling);
  } finally {
    vi.doUnmock('../pages/dashboard/InstanceHealth');
    error.mockRestore();
  }
});

it.each([
  ['ready', 'Up to date'],
  ['syncing', 'Syncing in background'],
  ['unavailable', 'Unavailable'],
])('shows %s history health without a toast', async (status, label) => {
  vi.mocked(fetchJSON).mockResolvedValue({ status, sources: 1, lastCheckedAt: '2026-10-22T10:00:00Z' });
  renderHealth();
  expect(await screen.findByText(label)).toBeVisible();
  expect(screen.getByText(/Last successful check/)).toBeVisible();
  expect(screen.getByRole('link', { name: 'Background tasks' })).toHaveAttribute('href', '/background-tasks');
  expect(screen.queryByText('History import needs attention')).not.toBeInTheDocument();
  expect(screen.getByText(/Analytics uses already-imported data/)).toBeVisible();
});

it.each([
  ['starting', 'Starting'],
  ['failed', 'Startup failed'],
] as const)('shows backend %s progress in health settings', async (state, label) => {
  vi.mocked(fetchJSON).mockResolvedValue({ status: 'syncing', sources: 1 });
  backendHealth.mockResolvedValue(new Response(JSON.stringify({ state, phase: 'Loading history' })));
  renderHealth();
  expect(await screen.findByText(label)).toBeVisible();
  expect(screen.getByText('Loading history')).toBeVisible();
  await screen.findByText('Syncing in background');
});

it('reports connection and health read failures without asserting the app is healthy', async () => {
  vi.mocked(fetchJSON).mockRejectedValue(new Error('offline'));
  useBackendStatus.setState({ unreachable: true, error: 'Connection lost' });
  renderHealth();
  expect(screen.getByText('Reconnecting')).toBeVisible();
  expect(await screen.findByText('Health check unavailable')).toBeVisible();
  expect(screen.getByText('Connection lost')).toBeVisible();
});

it('handles standalone servers without a startup endpoint', async () => {
  backendHealth.mockResolvedValue(new Response('', { status: 404 }));
  vi.mocked(fetchJSON).mockResolvedValue({ status: 'ready', sources: 1 });
  renderHealth();
  expect(await screen.findByText('Connected')).toBeVisible();
});

it.each([
  [503, { state: 'starting', phase: 'Unavailable' }],
  [200, { state: 'unknown', phase: 'Unknown' }],
  [200, { state: 'ready' }],
])('rejects unavailable or invalid backend health: %s %j', async (status, health) => {
  backendHealth.mockResolvedValue(new Response(JSON.stringify(health), { status }));
  vi.mocked(fetchJSON).mockResolvedValue({ status: 'ready', sources: 1 });
  renderHealth();
  expect(await screen.findByText('Reconnecting')).toBeVisible();
});

it('offers a diagnostics report to attach to a bug report', async () => {
  vi.mocked(fetchJSON).mockResolvedValue({ status: 'ready', sources: 1 });
  renderHealth();
  const link = await screen.findByRole('link', { name: 'Download report' });
  expect(link).toHaveAttribute('href', '/api/diagnostics');
  expect(link).toHaveAttribute('download');
  expect(screen.getByText(/Nothing is sent/)).toBeVisible();
});
