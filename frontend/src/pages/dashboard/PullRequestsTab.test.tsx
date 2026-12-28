// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, expect, it, vi } from 'vitest';
import { LINE_OPTIONS_LINES_CHANGED } from '../../lib/chartConfig';
import { HubCalendar } from './analyticsView';
import { PullRequestsTab } from './PullRequestsTab';

vi.mock('react-chartjs-2', () => {
  const chart = (kind: string) => ({ data }: { data: unknown }) => <div data-testid="chart" data-kind={kind} data-chart={JSON.stringify(data)} />;
  return { Bar: chart('bar'), Line: chart('line') };
});
vi.mock('../../components/ProjectScopePicker', () => ({ ProjectScopePicker: () => null }));
vi.mock('./context', () => ({ useDashboard: () => ({ projects: [], dirScope: '/repo', setDirScope: vi.fn() }) }));

const day = { date: '2026-12-27', merged: 3, open: 1, draft: 1, closed: 0, additions: 40, deletions: 15 };
const stats = { daily: [day], undated: 0, unsized: 0, unavailableMachines: 0 };
const fetchMock = vi.fn();
const reply = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal('fetch', fetchMock);
});

function show() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={['/analytics/pull-requests?days=7&machineId=lab']}>
        <HubCalendar.Provider value="2026-12-28"><PullRequestsTab /></HubCalendar.Provider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return client;
}

it('stacks states and mirrors removed lines for the selected range', async () => {
  fetchMock.mockImplementation(async () => reply(stats));
  show();
  const charts = await screen.findAllByTestId('chart');
  expect(charts.map((chart) => chart.dataset.kind)).toEqual(['bar', 'line']);
  const [created, lines] = charts.map((chart) => JSON.parse(chart.dataset.chart!));
  expect(created.datasets.map((d: { label: string; data: number[] }) => [d.label, d.data[0]])).toEqual([['Merged', 3], ['Open', 1], ['Draft', 1], ['Closed', 0]]);
  expect(lines.datasets.map((d: { data: number[] }) => d.data[0])).toEqual([40, -15]);
  expect(lines.datasets.map((d: { fill: string }) => d.fill)).toEqual(['origin', 'origin']);
  expect(screen.getByText('60% of created')).toBeInTheDocument();
  expect(screen.getByText('2 still open')).toBeInTheDocument();
  expect(screen.queryByText(/Machine:/)).not.toBeInTheDocument();
  const url = new URL(String(fetchMock.mock.calls[0][0]), 'http://x');
  expect(url.pathname).toBe('/api/analytics/pull-requests');
  expect(Object.fromEntries(url.searchParams)).toEqual({ from: '2026-12-22', to: '2026-12-28', dir: '/repo' });
});

it('says what is missing', async () => {
  fetchMock.mockImplementation(async () => reply({ daily: [], undated: 1, unsized: 2, unavailableMachines: 2 }));
  show();
  expect(await screen.findAllByText('No linked pull requests were created in this range.')).toHaveLength(2);
  expect(screen.getByText(/1 linked PR not shown: creation date unknown/)).toBeInTheDocument();
  expect(screen.getByText(/2 linked PRs not included: size unknown/)).toBeInTheDocument();
  expect(screen.getAllByText('Excludes 2 linked PRs of unknown size')).toHaveLength(2);
  expect(screen.getByText(/2 connected machines could not/)).toBeInTheDocument();
});

it('offers a retry when loading fails and keeps data when a refresh fails', async () => {
  fetchMock.mockImplementation(async () => reply({ error: 'no' }, 500));
  const client = show();
  await screen.findByText('Pull request stats unavailable');
  fetchMock.mockImplementation(async () => reply({ ...stats, unavailableMachines: 1 }));
  fireEvent.click(screen.getByRole('button', { name: /retry/i }));
  expect(await screen.findAllByTestId('chart')).toHaveLength(2);
  expect(screen.getByText(/One connected machine could not/)).toBeInTheDocument();
  fetchMock.mockImplementation(async () => reply({ error: 'no' }, 500));
  await client.refetchQueries();
  expect(await screen.findByText(/Refresh failed/)).toBeInTheDocument();
  expect(screen.getAllByTestId('chart')).toHaveLength(2);
});

it('labels removed lines as positive counts', () => {
  const { plugins, scales } = LINE_OPTIONS_LINES_CHANGED;
  expect(plugins.tooltip.callbacks.label({ dataset: { label: 'Removed' }, parsed: { y: -15 } })).toBe('Removed: 15');
  expect(scales.y.ticks.callback(-500)).toBe('500');
});
