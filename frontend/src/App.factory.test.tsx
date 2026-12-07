// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { AppRoutes } from './App';
import { useBetaFeatures } from './lib/betaFeatures';
import { useAddFactoryIssueComment, useClaimFactoryPlan, useCloseFactoryEpic, useCloseFactoryMol, useCreateWorkEpic, useDecideFactoryPlanGate, useDeliverFactoryEpicAsIs, useFactoryControl, useFactoryFormula, useOpenFactoryControl, useFactoryFormulas, useFactoryGraphIssues, useFactoryIssueComments, useFactoryIssues, useFactoryProposals, useFactoryQueue, useFactoryRemovedIssues, useMaterializeFactoryPlan, useMutateFactoryGraph, useProjects, useResolveFactoryAuthorityGate, useResolveFactoryRecoveryGate, useSessions, useCancelFactoryIssueTransfer, useSetFactoryEpicPaused, useTransferFactoryIssue, useWorkEpic, useWorkEpics } from './lib/queries';

vi.mock('./lib/queries', () => ({
  inboxEventRefresh: () => () => {},
  useSessions: vi.fn(),
  useWorkEpics: vi.fn(),
  useWorkEpic: vi.fn(),
  useFactoryIssues: vi.fn(),
	useFactoryRemovedIssues: vi.fn(),
	useFactoryGraphIssues: vi.fn(),
	useFactoryGraphTargets: vi.fn(() => ({ data: [] })),
	useFactoryIssueComments: vi.fn(),
	useAddFactoryIssueComment: vi.fn(),
	useTransferFactoryIssue: vi.fn(),
	useCancelFactoryIssueTransfer: vi.fn(),
	useMutateFactoryGraph: vi.fn(),
	useFactoryProposals: vi.fn(),
	useDecideFactoryPlanGate: vi.fn(),
	useResolveFactoryAuthorityGate: vi.fn(),
	useResolveFactoryRecoveryGate: vi.fn(),
	useFactoryQueue: vi.fn(),
	useCloseFactoryMol: vi.fn(),
	useCloseFactoryEpic: vi.fn(),
	useSetFactoryEpicPaused: vi.fn(),
	useDeliverFactoryEpicAsIs: vi.fn(),
	useFactoryControl: vi.fn(),
	useOpenFactoryControl: vi.fn(),
	useFactoryFormula: vi.fn(),
  useFactoryFormulas: vi.fn(),
  useProjects: vi.fn(),
  useCreateWorkEpic: vi.fn(),
  useSubscriptionUsage: () => ({ data: { providers: [] } }),
  useClaimFactoryPlan: vi.fn(),
  useMaterializeFactoryPlan: vi.fn(),
}));

function LocationProbe() {
  return <span data-testid="location">{useLocation().pathname}</span>;
}

// Factory pages are lazy route chunks: wait for the Suspense fallback to go.
async function renderRoute(path: string) {
  render(<QueryClientProvider client={new QueryClient()}><MemoryRouter initialEntries={[path]}><AppRoutes /><LocationProbe /></MemoryRouter></QueryClientProvider>);
  await waitFor(() => expect(screen.queryByText('Loading…')).not.toBeInTheDocument());
}

beforeEach(() => {
  useBetaFeatures.setState({ factory: true });
  vi.mocked(useWorkEpics).mockReturnValue({ data: [], isLoading: false, isError: false, refetch: vi.fn() } as never);
  vi.mocked(useWorkEpic).mockReturnValue({ data: undefined, isLoading: false, isError: false, refetch: vi.fn() } as never);
	vi.mocked(useFactoryIssues).mockReturnValue({ data: [], isLoading: false, isError: false, refetch: vi.fn() } as never);
	vi.mocked(useFactoryRemovedIssues).mockReturnValue({ data: [], isLoading: false, isError: false, refetch: vi.fn() } as never);
	vi.mocked(useFactoryGraphIssues).mockReturnValue([] as never);
	vi.mocked(useFactoryIssueComments).mockReturnValue({ data: [], isLoading: false, isError: false } as never);
	vi.mocked(useAddFactoryIssueComment).mockReturnValue({ mutate: vi.fn(), isPending: false, isError: false } as never);
	vi.mocked(useTransferFactoryIssue).mockReturnValue({ mutate: vi.fn(), isPending: false, isError: false } as never);
	vi.mocked(useCancelFactoryIssueTransfer).mockReturnValue({ mutate: vi.fn(), isPending: false, isError: false } as never);
	vi.mocked(useMutateFactoryGraph).mockReturnValue({ mutateAsync: vi.fn(), isPending: false, isError: false } as never);
	vi.mocked(useFactoryProposals).mockReturnValue({ data: [], isLoading: false, isError: false, refetch: vi.fn() } as never);
	vi.mocked(useDecideFactoryPlanGate).mockReturnValue({ mutate: vi.fn(), isPending: false } as never);
	vi.mocked(useResolveFactoryAuthorityGate).mockReturnValue({ mutate: vi.fn(), isPending: false } as never);
	vi.mocked(useResolveFactoryRecoveryGate).mockReturnValue({ mutate: vi.fn(), isPending: false } as never);
	vi.mocked(useFactoryQueue).mockReturnValue({ data: [], isLoading: false, isError: false, refetch: vi.fn() } as never);
	vi.mocked(useSessions).mockReturnValue({ data: [], isLoading: false, isError: false } as never);
	vi.mocked(useCloseFactoryMol).mockReturnValue({ mutate: vi.fn(), isPending: false, isError: false } as never);
	vi.mocked(useCloseFactoryEpic).mockReturnValue({ mutate: vi.fn(), isPending: false, isError: false } as never);
	vi.mocked(useSetFactoryEpicPaused).mockReturnValue({ mutate: vi.fn(), isPending: false, isError: false } as never);
	vi.mocked(useFactoryControl).mockReturnValue({ data: null, isLoading: false, isError: false } as never);
	vi.mocked(useOpenFactoryControl).mockReturnValue({ mutate: vi.fn(), isPending: false, isError: false } as never);
	vi.mocked(useDeliverFactoryEpicAsIs).mockReturnValue({ mutate: vi.fn(), isPending: false, isError: false, isSuccess: false } as never);
	vi.mocked(useFactoryFormula).mockReturnValue({ data: { id: 'ocman/tracer', version: 1, name: 'Tracer', source: '', hash: 'hash', sourceHash: 'source-hash', inputs: [], nodes: [], edges: [], valid: true }, isLoading: false, isError: false, refetch: vi.fn() } as never);
	vi.mocked(useFactoryFormulas).mockReturnValue({ data: [], isLoading: false, isError: false, refetch: vi.fn() } as never);
  vi.mocked(useProjects).mockReturnValue({ data: [], isLoading: false, isError: false, refetch: vi.fn() } as never);
  vi.mocked(useCreateWorkEpic).mockReturnValue({ mutateAsync: vi.fn(), isPending: false } as never);
  vi.mocked(useClaimFactoryPlan).mockReturnValue({ mutate: vi.fn(), isPending: false } as never);
  vi.mocked(useMaterializeFactoryPlan).mockReturnValue({ mutate: vi.fn(), isPending: false } as never);
});

describe('legacy routes', () => {
  it('redirects subscription usage to provider usage', async () => {
    await renderRoute('/subscription-usage');
    expect(screen.getByTestId('location')).toHaveTextContent('/provider-usage');
  });
});

describe('Factory routes', () => {
  it.each(['/factory', '/factory/overview', '/factory/how-to', '/factory/epics', '/factory/epics/e1', '/factory/issues', '/factory/issues/i1', '/factory/queue', '/factory/configuration'])(
    'requires opt-in before mounting %s', async (path) => {
      useBetaFeatures.setState({ factory: false });
      vi.mocked(useWorkEpics).mockClear();
      vi.mocked(useWorkEpic).mockClear();
      vi.mocked(useFactoryQueue).mockClear();
      await renderRoute(path);
      expect(screen.getByRole('heading', { name: 'Feature unavailable' })).toBeInTheDocument();
      expect(screen.getByRole('link', { name: 'Open beta settings' })).toHaveAttribute('href', '/settings?tab=app#setting-factory-beta');
      expect(useWorkEpics).not.toHaveBeenCalled();
      expect(useWorkEpic).not.toHaveBeenCalled();
      expect(useFactoryQueue).not.toHaveBeenCalled();
    },
  );

  it('unmounts an open Factory page when the beta is disabled', async () => {
    await renderRoute('/factory/how-to');
    expect(screen.getByRole('heading', { name: 'How Factory works' })).toBeInTheDocument();
    act(() => useBetaFeatures.setState({ factory: false }));
    expect(screen.queryByRole('heading', { name: 'How Factory works' })).not.toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Feature unavailable' })).toBeInTheDocument();
  });
  it('renders action inbox and live work on the Factory overview', async () => {
    await renderRoute('/factory');
    expect(screen.getByRole('heading', { name: 'Action inbox' })).toBeInTheDocument();
    expect(screen.getByText('Nothing needs your attention.')).toBeInTheDocument();
    expect(screen.getByText('No agents are working right now.')).toBeInTheDocument();
  });

  it('keeps the epic list focused on epics', async () => {
    await renderRoute('/factory/epics');
    expect(screen.getByRole('heading', { name: 'Epics' })).toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'Action inbox' })).not.toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'Live work' })).not.toBeInTheDocument();
  });

  it('explains the Factory process', async () => {
    await renderRoute('/factory/how-to');
    expect(screen.getByRole('heading', { name: 'How Factory works' })).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Create an epic' })).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Review the result' })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'How to', current: 'page' })).toHaveAttribute('href', '/factory/how-to');
  });

  it('renders an explicit loading state for epic routes', async () => {
    vi.mocked(useWorkEpics).mockReturnValue({ isLoading: true, isError: false } as never);
    await renderRoute('/factory/epics');
    expect(screen.getByRole('status')).toHaveTextContent('Loading epics…');
  });

  it('renders a retryable error state for the issue route', async () => {
    vi.mocked(useWorkEpics).mockReturnValue({ isLoading: false, isError: true, error: new Error('Factory unavailable'), refetch: vi.fn() } as never);
    await renderRoute('/factory/issues');
    expect(screen.getByRole('alert')).toHaveTextContent('Factory unavailable');
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument();
  });

  it('renders an epic graph', async () => {
    const epic = { id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', formulaId: 'ocman/tracer', formulaVersion: 1, formulaRevision: 1, formulaHash: 'hash', formulaOrigin: 'built-in', instantiationId: 'request-1' };
    vi.mocked(useWorkEpic).mockReturnValue({ data: epic, isLoading: false, isError: false } as never);
    vi.mocked(useFactoryIssues).mockReturnValue({ data: [
      { id: 'issue-1', epicId: epic.id, kind: 'mol', title: 'Child Formula', status: 'open', formulaId: 'custom/child', formulaVersion: 1, formulaHash: 'child-hash', bindings: { goal: 'Ship Factory' } },
      { id: 'issue-2', epicId: epic.id, parentId: 'issue-1', kind: 'task', title: 'Child work', status: 'open' },
    ], isLoading: false, isError: false } as never);
    await renderRoute('/factory/epics/epic-1');
    expect(screen.getByRole('heading', { name: 'Ship Factory' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Open issue issue-1' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Open issue issue-2' }));
    expect(screen.getByRole('dialog', { name: 'Issue issue-2' })).toHaveTextContent('Child work');
  });

  it('renders issues as tickets', async () => {
    const epic = { id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', formulaId: 'ocman/tracer', formulaVersion: 1, formulaRevision: 1, formulaHash: 'hash', formulaOrigin: 'built-in', instantiationId: 'request-1' };
    vi.mocked(useWorkEpics).mockReturnValue({ data: [epic], isLoading: false, isError: false } as never);
    vi.mocked(useFactoryGraphIssues).mockReturnValue([{ data: [{ id: 'issue-1', epicId: epic.id, kind: 'plan', project: '/repo', title: 'Plan Factory', status: 'open' }], isLoading: false, isError: false }] as never);
    await renderRoute('/factory/issues');
    expect(screen.getByRole('heading', { name: 'Factory issues' })).toBeInTheDocument();
		expect(screen.getByText('#issue-1')).toBeInTheDocument();
    expect(screen.getByText('Plan Factory')).toBeInTheDocument();
		expect(screen.getByRole('region', { name: 'Open issues' })).toBeInTheDocument();
  });
});
