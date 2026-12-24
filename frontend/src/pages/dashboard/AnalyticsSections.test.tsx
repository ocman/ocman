// @vitest-environment jsdom
import { HubCalendar } from './analyticsView';
import { InstanceHealth } from './InstanceHealth';
import { api } from '../../lib/api';
import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const lineOptions = vi.hoisted(() => vi.fn());
const barOptions = vi.hoisted(() => vi.fn());

vi.mock('react-chartjs-2', () => ({
  Bar: ({ data, options }: { data: unknown; options: unknown }) => {
    barOptions(options);
    return <div data-testid="bar-chart" data-chart={JSON.stringify(data)} />;
  },
  Doughnut: ({ data, options }: { data: unknown; options: unknown }) => (
    <div data-testid="doughnut-chart" data-chart={JSON.stringify(data)} data-options={JSON.stringify(options)} />
  ),
  Line: ({ data, options }: { data: unknown; options: unknown }) => {
    lineOptions(options);
    return <div data-testid="line-chart" data-chart={JSON.stringify(data)} data-options={JSON.stringify(options)} />;
  },
}));
vi.mock('../../components/ProjectScopePicker', () => ({ ProjectScopePicker: () => <div>project scope</div> }));
vi.mock('./context', () => ({ useDashboard: () => ({ projects: [], dirScope: '/repo', setDirScope: vi.fn() }) }));

const useActivity = vi.fn();
const useHourly = vi.fn();
const useSessionConcurrency = vi.fn();
const useUIUsage = vi.fn();
const useAgentRunHours = vi.fn();
const useHourlyTokens = vi.fn();
const useMetrics = vi.fn();
const useAnalyticsOverview = vi.fn();
const useDatabaseSizes = vi.fn();
const useModels = vi.fn();
const usePermissionStats = vi.fn();
const useMetricLogs = vi.fn();
vi.mock('../../lib/queries', () => ({
  useActivity: (...args: unknown[]) => useActivity(...args),
  useHourly: (...args: unknown[]) => useHourly(...args),
  useSessionConcurrency: (...args: unknown[]) => useSessionConcurrency(...args),
  useUIUsage: (...args: unknown[]) => useUIUsage(...args),
  useAgentRunHours: (...args: unknown[]) => useAgentRunHours(...args),
  useHourlyTokens: (...args: unknown[]) => useHourlyTokens(...args),
  useMetrics: (...args: unknown[]) => useMetrics(...args),
  useAnalyticsOverview: (...args: unknown[]) => useAnalyticsOverview(...args),
  useDatabaseSizes: (...args: unknown[]) => useDatabaseSizes(...args),
  useModels: (...args: unknown[]) => useModels(...args),
  usePermissionStats: (...args: unknown[]) => usePermissionStats(...args),
  useMetricLogs: (...args: unknown[]) => useMetricLogs(...args),
}));

import { ActivityTab } from './ActivityTab';
import { LogsTab } from './LogsTab';
import { ModelsTab } from './ModelsTab';
import { OverviewTab } from './OverviewTab';
import { PerformanceTab } from './PerformanceTab';
import { PermissionsTab } from './PermissionsTab';
import { useBetaFeatures } from '../../lib/betaFeatures';

const query = (data: unknown) => ({ data, isLoading: false, error: null });
const metrics = {
  availableAgents: ['build'],
  availableModels: ['provider/model'],
  summary: {
    requests: 1,
    completedRequests: 1,
    successfulRequests: 1,
    errorRequests: 0,
    errorRate: 0,
    totalTokens: 15,
    inputTokens: 10,
    outputTokens: 5,
    avgTokensPerSec: 5,
    avgDurationMs: 1000,
    p50DurationMs: 900,
    p95DurationMs: 1200,
    totalDurationMs: 1000,
    cacheHitRate: 0,
    cacheReadTokens: 0,
    cacheWriteTokens: 0,
    totalCost: 0.1,
    totalCalcCost: 0.1,
    totalEffectiveCost: 0.1,
    estimatedCostByType: { input: 0.01, output: 0.04, cacheRead: 0.02, cacheWrite: 0.03 },
    costPerSuccessfulRequest: 0.1,
  },
  series: [
    {
      label: 'Sep 1',
      avgOutputTokensSec: 5,
      inputTokens: 10,
      outputTokens: 5,
      cacheReadTokens: 0,
      avgDurationMs: 1000,
      p50DurationMs: 900,
      p95DurationMs: 1200,
      avgCacheEfficiency: 0,
      errorRate: 0,
    },
  ],
  stopReasons: [{ reason: 'end_turn', count: 1 }],
  dailyEstimatedCostByModel: { models: [], series: [] },
  dailyEffectiveCostByModel: { models: [], series: [] },
  costByModel: { models: [], series: [] },
  agents: [
    {
      agent: 'build',
      requests: 1,
      successfulRequests: 1,
      errorRequests: 0,
      errorRate: 0,
      inputTokens: 10,
      outputTokens: 5,
      totalTokens: 15,
      totalDurationMs: 1000,
      agentDurationMs: 1000,
      toolDurationMs: 0,
      unknownDurationMs: 0,
      effectiveCost: 0.1,
    },
  ],
};

function renderTab(component: React.ReactNode, path = '/') {
  return render(<MemoryRouter initialEntries={[path]}>{component}</MemoryRouter>);
}

describe('analytics sections', () => {
  beforeEach(() => {
    useBetaFeatures.setState({ factory: false });
    vi.clearAllMocks();
    useActivity.mockReturnValue(query([{ date: '2026-09-01', messages: 2, userMessages: 1, sessions: 1 }]));
    useHourly.mockReturnValue(query([{ hour: 12, sessions: 1 }]));
    useSessionConcurrency.mockReturnValue(
      query({
        bucketMs: 3_600_000,
        series: [
          { timestamp: 1000, sessions: 2 },
          { timestamp: 3_601_000, sessions: 0 },
        ],
      }),
    );
    useUIUsage.mockReturnValue(
      query([
        { date: '2026-09-01', activeSeconds: 7200 },
        { date: '2026-09-02', activeSeconds: 0 },
      ]),
    );
    useAgentRunHours.mockReturnValue(
      query([
        { timestamp: 3_600_000, minutes: 90 },
        { timestamp: 7_200_000, minutes: 0 },
      ]),
    );
    useHourlyTokens.mockReturnValue(query([]));
    useModels.mockReturnValue(query([{ provider: 'provider', model: 'model', count: 2, tokensIn: 10, tokensOut: 5 }]));
    useMetrics.mockReturnValue(query(metrics));
    useAnalyticsOverview.mockReturnValue(
      query({
        inventoryScope: 'local',
        totalSessions: 10,
        subagentSessions: 2,
        totalProjects: 2,
        totalRoutines: 1,
        routineRunsByStatus: { done: 3 },
        factoryEpicsByStatus: { active: 1 },
        factoryIssuesByStatus: { done: 4 },
        factoryAttemptsByPhase: { terminal: 5 },
        factoryAttemptsByTerminalOutcome: { successful: 4 },
      }),
    );
    useDatabaseSizes.mockReturnValue(
      query([
        { database: 'ocman', label: 'ocman', sampledAt: 1_757_500_000_000, sizeBytes: 10 * 1024 * 1024 },
        { database: 'opencode', label: 'OpenCode', sampledAt: 1_757_500_000_000, sizeBytes: 100 * 1024 * 1024 },
        { database: 'opencode', label: 'OpenCode', sampledAt: 1_757_503_600_000, sizeBytes: 120 * 1024 * 1024 },
        {
          database: 'statev2',
          label: 'Conversation history',
          sampledAt: 1_757_500_000_000,
          sizeBytes: 30 * 1024 * 1024,
        },
      ]),
    );
    usePermissionStats.mockReturnValue(
      query({
        eligibleRequests: 1,
        autoApprovedRate: 1,
        manualPreemptions: 0,
        manualPreemptionRate: 0,
        medianJudgmentDurationMs: 10,
        medianManualResponseDurationMs: 20,
        userDecisionCount: 1,
        userDecisionRate: 1,
        affectedSessions: 1,
        unresolvedEligibleRequests: 0,
        observedUserWaitMs: 5000,
        p50UserWaitMs: 5000,
        p95UserWaitMs: 5000,
        daily: [{ date: '2026-09-01', evaluationResults: { safe: 4 }, manualPreemptions: 1, observedUserWaitMs: 90000 }],
      }),
    );
    useMetricLogs.mockImplementation(({ kind }: { kind: string }) =>
      query({ kind, total: 0, availableAgents: [], availableModels: [], [`${kind}s`]: [] }),
    );
  });

  it('hides Factory inventory until enabled and responds to the beta toggle', () => {
    renderTab(<OverviewTab />);
    renderTab(<InstanceHealth />);
    const inventory = screen.getByRole('region', { name: 'All-time inventory' });
    expect(within(inventory).queryAllByText(/Factory/)).toHaveLength(0);
    expect(within(inventory).getByText('Sessions')).toBeInTheDocument();
    expect(within(inventory).getByText('Routine runs')).toBeInTheDocument();
    act(() => useBetaFeatures.setState({ factory: true }));
    for (const label of ['Factory epics', 'Factory issues', 'Factory attempts']) {
      expect(within(inventory).getByText(label)).toBeInTheDocument();
    }
    act(() => useBetaFeatures.setState({ factory: false }));
    expect(within(inventory).queryAllByText(/Factory/)).toHaveLength(0);
  });

  it('plots concurrent sessions on a timestamp axis with the activity filters', () => {
    renderTab(<ActivityTab />);
    expect(useSessionConcurrency).toHaveBeenCalledWith(expect.objectContaining({ days: 30, dir: '/repo' }));
    const card = screen.getByText('Active Parallel Sessions').closest('.chart-card') as HTMLElement;
    const chart = JSON.parse(within(card).getByTestId('line-chart').getAttribute('data-chart') ?? '{}');
    expect(chart.datasets[0].data).toEqual([
      { x: 1000, y: 2 },
      { x: 3_601_000, y: 0 },
    ]);
    const options = JSON.parse(within(card).getByTestId('line-chart').getAttribute('data-options') ?? '{}');
    expect(options.scales.x.type).toBe('linear');
    expect(options.scales.y.beginAtZero).toBe(true);
    expect(options.scales.y.ticks.precision).toBe(0);
    expect(options.interaction).toEqual({ mode: 'nearest', axis: 'x', intersect: false });
    const callbacks = lineOptions.mock.lastCall?.[0];
    expect(callbacks.scales.x.ticks.callback(1000)).toBe(
      new Date(1000).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit' }),
    );
    expect(callbacks.plugins.tooltip.callbacks.title([{ parsed: { x: 1000 } }])).toBe(new Date(1000).toLocaleString());
    expect(callbacks.plugins.tooltip.callbacks.title([])).toBe('');
    expect(screen.getByText(/excludes idle gaps and unfinished messages/)).toBeInTheDocument();
  });

  it('loads concurrency independently and shows its errors', () => {
    useSessionConcurrency.mockReturnValue({ data: undefined, isLoading: true, error: new Error('concurrency failed') });
    renderTab(<ActivityTab />);
    expect(screen.getByRole('status', { name: 'Loading parallel sessions' })).toBeInTheDocument();
    expect(screen.getByText('concurrency failed')).toBeInTheDocument();
    expect(screen.getByText('Daily Messages')).toBeInTheDocument();
  });

  it('handles absent concurrency history without inventing active sessions', () => {
    useSessionConcurrency.mockReturnValue(query(undefined));
    renderTab(<ActivityTab />);
    const card = screen.getByText('Active Parallel Sessions').closest('.chart-card') as HTMLElement;
    const chart = JSON.parse(within(card).getByTestId('line-chart').getAttribute('data-chart') ?? '{}');
    expect(chart.datasets[0].data).toEqual([]);
    expect(screen.getByText(/Peak per 1-hour bucket/)).toBeInTheDocument();
  });

  it('shows a visible marker for a single concurrency bucket', () => {
    useSessionConcurrency.mockReturnValue(query({ bucketMs: 3_600_000, series: [{ timestamp: 1000, sessions: 2 }] }));
    renderTab(<ActivityTab />);
    const card = screen.getByText('Active Parallel Sessions').closest('.chart-card') as HTMLElement;
    const chart = JSON.parse(within(card).getByTestId('line-chart').getAttribute('data-chart') ?? '{}');
    expect(chart.datasets[0].data).toEqual([{ x: 1000, y: 2 }]);
    expect(chart.datasets[0].pointRadius).toBeGreaterThan(0);
  });

  it('loads each activity graph independently', () => {
    useActivity
      .mockReturnValueOnce({ data: undefined, isLoading: true, error: null })
      .mockReturnValueOnce(query([{ date: '2026-09-01', messages: 2, userMessages: 1, sessions: 1 }]));
    renderTab(<ActivityTab />);
    expect(screen.getByRole('status', { name: 'Loading activity heatmap' })).toBeInTheDocument();
    expect(screen.getByText('Daily Messages')).toBeInTheDocument();
    expect(screen.getByText('Sessions by Hour of Day')).toBeInTheDocument();
  });

  it('owns model and cost filtering', () => {
    renderTab(<ModelsTab />);
    expect(screen.getByRole('columnheader', { name: /Effective/ })).toBeInTheDocument();
    expect(screen.queryByTestId('doughnut-chart')).toBeNull();
    expect(screen.queryByText(/subscription burndown/i)).not.toBeInTheDocument();
    expect(screen.getByRole('combobox', { name: 'Model' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('combobox', { name: 'Last' }));
    fireEvent.click(screen.getByRole('option', { name: '7 days' }));
    expect(useMetrics).toHaveBeenLastCalledWith(expect.objectContaining({ days: 7 }), expect.anything());
    fireEvent.click(screen.getByRole('combobox', { name: 'Last' }));
    fireEvent.click(screen.getByRole('option', { name: 'All time' }));
    expect(useMetrics).toHaveBeenLastCalledWith(expect.objectContaining({ days: 0 }), { enabled: false });
  });

  it('compares and drills into grouped spend', () => {
    const point = {
      name: 'provider/model',
      date: '2026-09-01',
      requests: 2,
      tokens: 100,
      reported: 1,
      effective: 2,
      requestEffective: 2,
      savings: 0.1,
    };
    useMetrics.mockReturnValue(query({ ...metrics, breakdown: [point, { ...point, name: 'other', effective: 4 }] }));
    renderTab(<ModelsTab />, '/?owner=one');
    expect(screen.getByRole('link', { name: 'provider/model' })).toHaveAttribute(
      'href',
      '/analytics/logs?owner=one&log=request&model=provider%2Fmodel',
    );
    expect(screen.getByRole('link', { name: 'other' })).toBe(screen.getAllByRole('link')[0]);
    fireEvent.click(screen.getByRole('button', { name: /Effective/ }));
    expect(screen.getAllByRole('link')[0]).toHaveTextContent('provider/model');
    fireEvent.change(screen.getByLabelText('Group by'), { target: { value: 'agent' } });
    expect(screen.getAllByRole('link')[0].getAttribute('href')).toContain('agent=');
    expect(screen.getByTestId('bar-chart')).toAppearBefore(screen.getByRole('table'));
  });

  it('charts what side questions cost without a request, but not groups from the earlier period only', () => {
    const point = { name: 'side', date: '2026-09-01', requests: 0, tokens: 10, reported: 1, effective: 1, requestEffective: 0 };
    useMetrics.mockImplementation((_: unknown, options?: unknown) =>
      query({ ...metrics, breakdown: options ? [{ ...point, name: 'gone' }] : [point] }));
    renderTab(<ModelsTab />, '/?from=2026-09-01&to=2026-09-01&compare=1');
    const chart = JSON.parse(screen.getByTestId('bar-chart').getAttribute('data-chart') ?? '{}');
    expect(chart.datasets.map((set: { label: string; data: number[] }) => [set.label, set.data])).toEqual([['side', [1]]]);
    expect(screen.getByRole('link', { name: 'gone' })).toBeVisible();
  });

  it('switches the daily series and comparison', () => {
    renderTab(<OverviewTab />, '/?from=2025-01-01&to=2025-01-02');
    expect(useMetrics).toHaveBeenLastCalledWith(expect.objectContaining({ from: '2024-12-30', to: '2024-12-31' }), {
      enabled: true,
    });
    fireEvent.click(screen.getByRole('button', { name: /Tokens/ }));
    expect(screen.getByText('Daily tokens')).toBeVisible();
    fireEvent.click(screen.getByLabelText('Previous period'));
    expect(screen.getByTestId('line-chart').getAttribute('data-chart')).not.toContain('Previous');
  });

  it('shows partial model query failures', () => {
    useMetrics.mockReturnValue({ ...query(undefined), error: new Error('cost failed') });
    renderTab(<ModelsTab />);
    expect(screen.getByText('cost failed')).toBeInTheDocument();
  });

  it('stacks total waiting time by agent and tools in seconds', () => {
    useMetrics.mockReturnValue(
      query({
        ...metrics,
        agents: [
          {
            ...metrics.agents[0],
            agent: 'build',
            agentDurationMs: 2000,
            toolDurationMs: 8000,
            unknownDurationMs: 1000,
          },
          { ...metrics.agents[0], agent: '', agentDurationMs: 500, toolDurationMs: 0, unknownDurationMs: 0 },
        ],
      }),
    );
    renderTab(<PerformanceTab />);
    const card = screen.getByText('Waiting Time by Agent').closest('.chart-card') as HTMLElement;
    const chart = JSON.parse(within(card).getByTestId('bar-chart').getAttribute('data-chart') ?? '{}');
    expect(chart.labels).toEqual(['build', 'Unknown agent']);
    expect(chart.datasets.map((dataset: { label: string; data: number[] }) => [dataset.label, dataset.data])).toEqual([
      ['Agent response', [2, 0.5]],
      ['Tools', [8, 0]],
      ['Unknown timing', [1, 0]],
    ]);
    expect(screen.getByText(/Parallel tools count once/)).toBeInTheDocument();
  });

  it('shows an empty waiting-time graph when no requests match', () => {
    useMetrics.mockReturnValue(query({ ...metrics, agents: [] }));
    renderTab(<PerformanceTab />);
    expect(screen.getByText('No recorded waiting time for these filters.')).toBeInTheDocument();
  });

  it('uses chart skeletons while graph data loads', () => {
    useMetrics.mockReturnValue({ data: undefined, isLoading: true, error: null });
    renderTab(<PerformanceTab />);
    expect(screen.getByRole('status', { name: 'Loading request latency' })).toBeInTheDocument();
    expect(screen.getByRole('status', { name: 'Loading waiting time' })).toBeInTheDocument();
    expect(document.querySelector('.oc-spinner')).not.toBeInTheDocument();
  });

  const startsByDay = (rows: [string, number][]) =>
    query(rows.map(([date, sessions]) => ({ date, messages: 0, userMessages: 0, sessions })));
  const sessionsStat = () => screen.getByText('Sessions', { selector: '.an-kpi span' }).parentElement!;
  // The first returned day is the rolling cutoff's partly counted day.
  const retained = startsByDay([['2026-08-29', 9], ['2026-08-30', 1], ['2026-08-31', 3], ['2026-09-01', 2], ['2026-09-02', 4]]);

  it('shows sessions started in the selected range on the overview', () => {
    useActivity.mockReturnValue(retained);
    renderTab(<OverviewTab />, '/analytics/overview?from=2026-09-01&to=2026-09-02');

    expect(useActivity).toHaveBeenCalledWith({ dir: '/repo' });
    expect(within(sessionsStat()).getByText('6')).toBeInTheDocument();
    expect(within(sessionsStat()).getByText('+50.0%')).toBeInTheDocument();
    expect(screen.getByText('Sessions started per day')).toBeInTheDocument();
    const chart = JSON.parse(screen.getByTestId('bar-chart').dataset.chart!);
    expect(chart.labels).toEqual(['2026-09-01', '2026-09-02']);
    expect(chart.datasets[0].data).toEqual([2, 4]);
  });

  it('scopes overview session counts to the selected machine', () => {
    renderTab(<OverviewTab />, '/analytics/overview?machineId=lab');
    expect(useActivity).toHaveBeenCalledWith({ dir: '/repo', machineId: 'lab' });
  });

  it('keeps sessions visible when request metrics fail', () => {
    useActivity.mockReturnValue(retained);
    useMetrics.mockReturnValue({ data: undefined, isLoading: false, error: new Error('metrics failed') });
    renderTab(<OverviewTab />, '/analytics/overview?from=2026-09-01&to=2026-09-02');

    expect(screen.getByText('metrics failed')).toBeInTheDocument();
    expect(screen.queryByText('Effective cost')).not.toBeInTheDocument();
    expect(within(sessionsStat()).getByText('6')).toBeInTheDocument();
    expect(within(sessionsStat()).getByText('+50.0%')).toBeInTheDocument();
    expect(screen.getByText('Sessions started per day')).toBeInTheDocument();
  });

  it('compares sessions when only the previous request metrics fail', () => {
    useActivity.mockReturnValue(retained);
    useMetrics.mockImplementation((params: { from?: string }) =>
      params.from === '2026-08-30' ? { data: undefined, isLoading: false, error: new Error('prior failed') } : query(metrics),
    );
    renderTab(<OverviewTab />, '/analytics/overview?from=2026-09-01&to=2026-09-02');

    expect(screen.getByText('Comparison unavailable')).toBeInTheDocument();
    expect(within(sessionsStat()).getByText('+50.0%')).toBeInTheDocument();
  });

  it('does not compare against a previous period that history only partly covers', () => {
    useActivity.mockReturnValue(retained);
    renderTab(<OverviewTab />, '/analytics/overview?from=2026-08-31&to=2026-09-01');

    expect(within(sessionsStat()).getByText('5')).toBeInTheDocument();
    expect(within(sessionsStat()).getByText('—')).toBeInTheDocument();
  });

  it('labels partly retained ranges', () => {
    useActivity.mockReturnValue(retained);
    renderTab(<OverviewTab />, '/analytics/overview?from=2026-08-28&to=2026-09-02');

    expect(within(sessionsStat()).getByText('10')).toBeInTheDocument();
    expect(within(sessionsStat()).getByText('Retained from 2026-08-30')).toBeInTheDocument();
    expect(screen.getByText(/This range is retained from 2026-08-30\./)).toBeInTheDocument();
  });

  it('shows ranges outside retained history as unavailable, not zero', () => {
    useActivity.mockReturnValue(retained);
    renderTab(<OverviewTab />, '/analytics/overview?from=2025-01-01&to=2025-01-02');

    expect(within(sessionsStat()).getByText('—')).toBeInTheDocument();
    expect(within(sessionsStat()).getByText('Outside retained history')).toBeInTheDocument();
    expect(within(sessionsStat()).queryByText('0')).not.toBeInTheDocument();
    expect(screen.getByText('No retained session history for this range.')).toBeInTheDocument();
    expect(screen.queryByTestId('bar-chart')).not.toBeInTheDocument();
  });

  it('labels all-time session totals as the retained year', () => {
    useActivity.mockReturnValue(retained);
    renderTab(<OverviewTab />, '/analytics/overview?days=0');

    expect(within(sessionsStat()).getByText('10')).toBeInTheDocument();
    expect(within(sessionsStat()).getByText('Last 12 months')).toBeInTheDocument();
  });

  it('loads and fails session counts without hiding request metrics', () => {
    useActivity.mockReturnValue({ data: undefined, isLoading: true, error: null });
    const { unmount } = renderTab(<OverviewTab />);
    expect(screen.getByRole('status', { name: 'Loading sessions started' })).toBeInTheDocument();
    unmount();

    const refetch = vi.fn();
    useActivity.mockReturnValue({ data: undefined, isLoading: false, isFetching: false, error: new Error('nope'), refetch });
    renderTab(<OverviewTab />);
    expect(screen.getByText('Effective cost')).toBeInTheDocument();
    expect(screen.getByText('Session counts unavailable.')).toBeInTheDocument();
    expect(screen.queryByText('Sessions started per day')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(refetch).toHaveBeenCalled();
  });

  it('keeps separate overview loaders in their eventual slots', () => {
    useAnalyticsOverview.mockReturnValue({ data: undefined, isLoading: true, error: null });
    useMetrics.mockReturnValue({ data: undefined, isLoading: true, error: null });
    useDatabaseSizes.mockReturnValue({ data: undefined, isLoading: true, error: null });
    renderTab(<OverviewTab />);

    expect(screen.getByRole('status', { name: 'Loading request summary' })).toBeInTheDocument();
    expect(screen.getByRole('status', { name: 'Loading daily activity' })).toBeInTheDocument();
    renderTab(<InstanceHealth />);
    expect(screen.getByRole('status', { name: 'Loading inventory' })).toBeInTheDocument();
    expect(screen.getByRole('status', { name: 'Loading database sizes' })).toBeInTheDocument();
  });

  it('renders database sizes independently of request metrics', () => {
    useMetrics.mockReturnValue({ data: undefined, isLoading: false, error: new Error('metrics failed') });
    renderTab(<OverviewTab />);
    expect(screen.getByText('metrics failed')).toBeInTheDocument();
    renderTab(<InstanceHealth />);
    expect(screen.getByText('Database Size (log scale)')).toBeInTheDocument();
  });

  it('shows database size errors and empty history', () => {
    useDatabaseSizes.mockReturnValue({ data: [], isLoading: false, error: new Error('sizes failed') });
    renderTab(<OverviewTab />);
    renderTab(<InstanceHealth />);
    expect(screen.getByText('sizes failed')).toBeInTheDocument();
    expect(screen.getByText('No database size samples yet.')).toBeInTheDocument();
  });

  it('queries permission data independently', () => {
    renderTab(<PermissionsTab />);
    expect(usePermissionStats.mock.calls[0][0]).toMatchObject({ days: 30, dir: '/repo' });
    expect(screen.getByText('Eligible requests')).toBeInTheDocument();
    expect(screen.getByText('Observed user wait per day')).toAppearBefore(screen.getByText('Manual preemptions'));
    expect(screen.getByText('Observed user wait')).toBeInTheDocument();
    const [approvals, waits] = screen.getAllByTestId('bar-chart').map(chart => JSON.parse(chart.dataset.chart!));
    expect(approvals.datasets[0].data).toEqual([4]);
    expect(waits.datasets[0].data).toEqual([1.5]);
  });

  it('limits daily message counts to the selected days while keeping the yearly heatmap', () => {
    useActivity.mockReturnValue(query([
      { date: '2026-08-31', messages: 5, userMessages: 2, sessions: 1 },
      { date: '2026-09-01', messages: 8, userMessages: 3, sessions: 2 },
    ]));
    renderTab(<ActivityTab />, '/?from=2026-09-01&to=2026-09-01');
    const daily = screen.getAllByTestId('bar-chart').map(chart => JSON.parse(chart.dataset.chart!))
      .find(chart => chart.datasets[0].label === 'User Prompts');
    expect(daily.datasets).toMatchObject([{ data: [3] }, { data: [8] }]);
    expect(screen.getByText('13 messages in the last 12 months')).toBeVisible();
    expect(screen.getByText(/1 main sessions · 5 assistant turns/)).toBeVisible();
  });

  it('searches requests, preserves public session identity and distinguishes unpriced requests', () => {
    const request = {
      id: 'm',
      sessionId: 'owner/public',
      model: 'p/model',
      timeCreated: 1700000000000,
      effectiveCost: 0,
      cost: 0,
      calcCost: 0,
    };
    useMetricLogs.mockReturnValue(query({ total: 1, requests: [request] }));
    renderTab(<LogsTab />, '/analytics/logs?log=request&page=1');
    fireEvent.change(screen.getByLabelText('Search requests'), { target: { value: 'search' } });
    expect(useMetricLogs).toHaveBeenLastCalledWith(expect.objectContaining({ search: 'search', offset: 0 }));
    fireEvent.click(screen.getByRole('button', { name: 'p/model' }));
    expect(screen.getByText('Unavailable')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /originating session/ })).toHaveAttribute(
      'href',
      '/session/owner%2Fpublic',
    );
  });

  it('ranks slow requests before pagination and carries the request into logs', () => {
    useMetricLogs.mockReturnValue(
      query({ requests: [{ id: 'm', sessionId: 's', durationMs: 2000, model: 'p/model' }] }),
    );
    renderTab(<PerformanceTab />, '/analytics/performance?machine=lab&dir=parent&exactDir=parent');
    expect(useMetricLogs).toHaveBeenCalledWith(expect.objectContaining({ order: 'duration', limit: 5 }));
    expect(screen.getByText('Cache Efficiency')).toAppearBefore(screen.getByText('Slowest requests'));
    expect(screen.getByRole('link', { name: /2000 ms/ })).toHaveAttribute(
      'href',
      '/analytics/logs?machine=lab&dir=parent&request=m&sid=s&focus=1&log=request',
    );
  });

  it('retries an incomplete export and downloads the entire filtered selection', async () => {
    const data = { kind: 'request' as const, total: 1, availableAgents: [], availableModels: [], requests: [] };
    useMetricLogs.mockReturnValue(query(data));
    const fetch = vi
      .spyOn(api, 'metricLogs')
      .mockResolvedValueOnce(data)
      .mockResolvedValueOnce({ ...data, total: 0 });
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
    const create = vi.fn(() => 'blob:csv');
    class BlobURL extends URL {
      static createObjectURL = create;
      static revokeObjectURL = vi.fn();
    }
    vi.stubGlobal('URL', BlobURL);
    try {
      renderTab(<LogsTab />, '/analytics/logs?log=request&search=atlas&machineId=lab');
      fireEvent.click(screen.getByText('Export all CSV'));
      expect(await screen.findByText(/Export failed/)).toBeVisible();
      expect(click).not.toHaveBeenCalled();
      fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
      await vi.waitFor(() => expect(click).toHaveBeenCalledOnce());
      expect(fetch).toHaveBeenLastCalledWith(expect.objectContaining({ limit: -1, search: 'atlas', machineId: 'lab' }));
      expect(create).toHaveBeenCalledOnce();
    } finally {
      vi.unstubAllGlobals();
      click.mockRestore();
      fetch.mockRestore();
    }
  });

  it('configures a budget and toggles the comparison and forecast independently', () => {
    renderTab(<OverviewTab />, '/analytics/overview?machineId=lab');
    fireEvent.click(screen.getByText('Customize dashboard'));
    fireEvent.change(screen.getByLabelText(/Budget for this view/), { target: { value: '2' } });
    expect(screen.getByText(/1\.90 left/)).toBeVisible();
    fireEvent.click(screen.getByLabelText('Forecast'));
    fireEvent.click(screen.getByLabelText('Spend spikes'));
    expect(screen.queryByText(/7-day forecast/)).toBeNull();
    fireEvent.change(screen.getByLabelText('Contributors'), { target: { value: '0' } });
    expect(screen.queryByText(/Largest cost changes/)).toBeNull();
    fireEvent.click(screen.getByText(/Machine: lab/));
    fireEvent.click(screen.getByRole('combobox', { name: 'Last' }));
    fireEvent.click(screen.getByRole('option', { name: 'Custom' }));
    fireEvent.change(screen.getByLabelText('From'), { target: { value: '2024-01-01' } });
    fireEvent.change(screen.getByLabelText('Through'), { target: { value: '2024-01-02' } });
    expect(useMetrics.mock.calls.at(-2)?.[0]).toMatchObject({
      from: '2024-01-01',
      to: '2024-01-02',
      machineId: undefined,
    });
    act(() => lineOptions.mock.lastCall?.[0].onClick(null, [{ index: 1 }]));
    expect(screen.getByLabelText('From')).toHaveValue('2024-01-02');
  });

  it('scrolls the heatmap in both directions and leaves browser shortcuts alone', () => {
    renderTab(<ActivityTab />);
    const grid = screen.getByRole('region', { name: 'Activity over the last 12 months' });
    fireEvent.keyDown(grid, { key: 'ArrowRight' });
    expect(grid.scrollLeft).toBeGreaterThan(0);
    expect(fireEvent.keyDown(grid, { key: 'ArrowLeft', altKey: true })).toBe(true);
    expect(fireEvent.keyDown(grid, { key: 'Tab' })).toBe(true);
    fireEvent.keyDown(grid, { key: 'ArrowLeft' });
    expect(grid.scrollLeft).toBe(0);
  });

  it('shows distinct hourly origins and the heatmap day details', () => {
    useHourly.mockReturnValue(query([{ hour: 10, sessions: 10, interactive: 3, routines: 2, subagents: 4 }]));
    renderTab(<ActivityTab />);
    const chart = JSON.parse(screen.getAllByTestId('bar-chart').at(-1)!.getAttribute('data-chart')!);
    expect(chart.datasets.map((d: { data: number[] }) => d.data[0])).toEqual([3, 2, 1, 4]);
    const cell = document.querySelector('.heatmap-week .heatmap-day')!;
    fireEvent.mouseEnter(cell);
    expect(screen.getByText(/2026-09-01: 2 messages/)).toBeVisible();
    fireEvent.mouseLeave(cell);
    expect(screen.queryByText(/2026-09-01: 2 messages/)).toBeNull();
    const time = barOptions.mock.calls[0][0];
    expect(time.scales.x.ticks.callback(3600000)).toBeTruthy();
    expect(time.plugins.tooltip.callbacks.title([{ parsed: { x: 3600000 } }])).toContain('01:00 UTC');
    expect(time.plugins.tooltip.callbacks.label({ parsed: { y: 90 } })).toContain('90.0');
  });

  it('replaces an expired saved page', () => {
    renderTab(<LogsTab />, '/analytics/logs?log=request&page=2&search=repo');
    expect(useMetricLogs).toHaveBeenLastCalledWith(expect.objectContaining({ offset: 0, search: 'repo' }));
  });
  it('opens the day in the clicked previous series', () => {
    renderTab(<OverviewTab />, '/analytics/overview?from=2025-01-01&to=2025-01-02');
    act(() => lineOptions.mock.lastCall?.[0].onClick(null, [{ index: 1, datasetIndex: 1 }]));
    expect(screen.getByLabelText('From')).toHaveValue('2024-12-31');
  });
  it('does not present a failed initial storage read as empty', () => {
    const refetch = vi.fn();
    useDatabaseSizes.mockReturnValue({ error: new Error('failed'), refetch });
    renderTab(<InstanceHealth />);
    expect(screen.queryByText('No database size samples yet.')).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(refetch).toHaveBeenCalled();
  });
  it('distinguishes a failed forecast request from incomplete history', () => {
    const refetch = vi.fn();
    useMetrics.mockReturnValueOnce({ error: new Error('failed'), refetch });
    renderTab(<OverviewTab />, '/analytics/overview?days=7');
    expect(screen.queryByText(/Needs 7 complete days/)).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(refetch).toHaveBeenCalledOnce();
  });

  it('fetches seven closed dates when comparison is off', () => {
    renderTab(<OverviewTab />, '/analytics/overview?days=7&compare=off');
    const today = new Date().toLocaleDateString('sv-SE');
    expect(
      useMetrics.mock.calls.some(
        ([params]) =>
          Date.parse(today) - Date.parse(params.from) === 7 * 86400000 &&
          Date.parse(today) - Date.parse(params.to) === 86400000,
      ),
    ).toBe(true);
  });
  it('fetches only the selected log grain', () => {
    renderTab(<LogsTab />);
    expect(useMetricLogs).toHaveBeenLastCalledWith(expect.objectContaining({ kind: 'project', projectLimit: 20 }));
    fireEvent.keyDown(screen.getByRole('tab', { name: 'Request Log' }), { key: 'Enter' });
    expect(useMetricLogs).toHaveBeenLastCalledWith(expect.objectContaining({ kind: 'request', limit: 20 }));
    expect(screen.getByText(/No matching requests/)).toBeVisible();
    fireEvent.keyDown(screen.getByRole('tab', { name: 'Project Log' }), { key: 'Enter' });
    expect(useMetricLogs).toHaveBeenLastCalledWith(expect.objectContaining({ kind: 'project', projectLimit: 20 }));
  });

  it.each([
    ['request', 'Request Log'],
    ['session', 'Session Log'],
    ['invalid', 'Project Log'],
  ])('restores the log view from ?log=%s', (kind, tabName) => {
    renderTab(<LogsTab />, `/analytics/logs?log=${kind}`);
    expect(screen.getByRole('tab', { name: tabName, selected: true })).toBeInTheDocument();
  });

  it('announces only the active log loader and retains stale tables during a failed refresh', () => {
    useMetricLogs.mockReturnValue({ data: undefined, isLoading: true, error: null });
    const { rerender } = renderTab(<LogsTab />);

    expect(screen.getAllByRole('status').find((el) => el.textContent)!).toHaveTextContent('Loading logs...');
    expect(screen.getAllByRole('status').find((el) => el.textContent)!.firstElementChild).toHaveAttribute(
      'aria-hidden',
      'true',
    );
    expect(screen.queryByRole('table')).not.toBeInTheDocument();

    const refetch = vi.fn();
    const failedRefresh = {
      data: { kind: 'project', total: 0, availableAgents: [], availableModels: [], projects: [] },
      isLoading: false,
      error: new Error('Refresh failed'),
      refetch,
    };
    useMetricLogs.mockReturnValue({ ...failedRefresh, isFetching: false });
    rerender(
      <MemoryRouter>
        <LogsTab />
      </MemoryRouter>,
    );
    expect(screen.queryByText('Loading logs...')).not.toBeInTheDocument();
    expect(screen.getByRole('table')).toBeInTheDocument();
    expect(screen.getByText('No projects matched the current filters')).toBeInTheDocument();
    const warning = screen.getAllByRole('status').find((el) => el.textContent)!;
    expect(warning).toHaveTextContent('Refresh failed');
    const retry = within(warning).getByRole('button', { name: 'Retry' });
    fireEvent.click(retry);
    expect(refetch).toHaveBeenCalledTimes(1);

    useMetricLogs.mockReturnValue({ ...failedRefresh, isFetching: true });
    rerender(
      <MemoryRouter>
        <LogsTab />
      </MemoryRouter>,
    );
    expect(retry).toBeDisabled();
    expect(screen.getByRole('table')).toBeInTheDocument();
  });

  it('offers Retry after an initial log failure without showing empty results', () => {
    const refetch = vi.fn();
    useMetricLogs.mockReturnValue({ data: undefined, isLoading: false, error: new Error('Logs failed'), refetch });
    renderTab(<LogsTab />);
    expect(screen.queryByText('Loading logs...')).not.toBeInTheDocument();
    expect(screen.queryByRole('table')).not.toBeInTheDocument();
    const error = screen.getByRole('alert');
    expect(error).toHaveTextContent('Logs failed');
    fireEvent.click(within(error).getByRole('button', { name: 'Retry' }));
    expect(refetch).toHaveBeenCalledTimes(1);
  });
});

it.each(['2025-01-01', '2025-01-03'])('uses hub day %s for presets and closed periods across timezones', (today) => {
  useMetrics.mockClear();
  useMetrics.mockReturnValue(query(metrics));
  renderTab(
    <HubCalendar.Provider value={today}>
      <OverviewTab />
    </HubCalendar.Provider>,
    '/?days=7',
  );
  expect(useMetrics.mock.calls[1][0].to).toBe(today);
  expect(Date.parse(today) - Date.parse(useMetrics.mock.calls[0][0].to)).toBe(86400000);
});
