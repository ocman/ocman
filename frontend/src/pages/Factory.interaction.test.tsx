// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useBetaFeatures } from '../lib/betaFeatures';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { ReactNode } from 'react';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, type FactoryClaimedPlan } from '../lib/api';
import { FactoryConfiguration, FactoryEpicDetail, FactoryEpics, FactoryOverview, FactoryQueue } from './Factory';
import { FactoryPlanApproval } from '../components/FactoryPlanApproval';
const workflowSource = `version: 2
name: Tracer
steps:
  plan:
    kind: planning
    prompt: Plan the work.
  approve:
    kind: approval
    needs: [plan]
  implement:
    kind: implementation
    needs: [approve]
    prompt: Implement the assigned task.
  verify:
    kind: verification
    needs: [implement]
    prompt: Run the checks.
  deliver:
    kind: delivery
    needs: [verify]
    prompt: Open the pull request.
`;

vi.mock('../lib/api', () => ({ fetchJSON: vi.fn().mockResolvedValue({ total: { tokens: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 }, cost: 0, estCost: 0 }, phases: Object.fromEntries(['plan', 'implement', 'verify', 'deliver'].map((phase) => [phase, { tokens: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 }, cost: 0, estCost: 0 }])), attempts: [], incomplete: false }), api: {
		sessionModels: vi.fn(),
		prepareSession: vi.fn(),
    factoryEpics: vi.fn(),
    projects: vi.fn(),
    sessions: vi.fn(),
  factoryEpic: vi.fn(),
   createFactoryEpic: vi.fn(),
		factoryClaimPlan: vi.fn(),
		factoryMaterialize: vi.fn(),
		reopenFactoryIssue: vi.fn(),
		discussFactoryIssue: vi.fn(),
		factoryControl: vi.fn(),
		openFactoryControl: vi.fn(),
		factoryIssues: vi.fn(),
    factoryGraphTargets: vi.fn().mockResolvedValue([]),
		factoryIssueComments: vi.fn(),
		addFactoryIssueComment: vi.fn(),
    factoryRemovedIssues: vi.fn(),
    mutateFactoryGraph: vi.fn(),
		factoryQueue: vi.fn(),
		resolveFactoryRecoveryGate: vi.fn(),
		resolveFactoryAuthorityGate: vi.fn(),
		resolveFactoryProjectGate: vi.fn(),
    factoryProposals: vi.fn(),
    factoryPlanGate: vi.fn(),
		factoryCloseMol: vi.fn(),
		factoryCloseEpic: vi.fn(),
		factorySetEpicPaused: vi.fn(),
		factoryDeliverAsIs: vi.fn(),
		transferFactoryIssue: vi.fn(),
   factoryFormula: vi.fn(),
   factoryFormulas: vi.fn(),
   validateFactoryFormula: vi.fn(),
    previewFactoryFormula: vi.fn(),
    saveFactoryFormula: vi.fn(),
    factoryCapacityPolicy: vi.fn(),
    setFactoryCapacityPolicy: vi.fn(),
} }));

function renderFactory(children: ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={client}>{children}</QueryClientProvider>);
}

it('shows Queue usage for a planning-only Epic', async () => {
	vi.mocked(api.factoryEpics).mockResolvedValue([{ id: 'planning-epic', goal: 'Planning only', status: 'open', initialProject: '/repo', progress: { requiredTotal: 1, requiredSucceeded: 0, optionalOpen: 0 }, attempts: [{ id: 'plan-attempt', workId: 'planning-epic.1', phase: 'active', session: { platform: 'opencode', id: 'plan-session' } }] }] as never);
	renderFactory(<MemoryRouter><FactoryQueue /></MemoryRouter>);
	expect(await screen.findByRole('table', { name: 'Phase usage for planning-epic' })).toBeInTheDocument();
});

function LocationMarker() {
	const location = useLocation();
	return <p>{location.pathname}{location.search}</p>;
}

async function fillEpicForm(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole('button', { name: 'New epic' }));
  await user.type(screen.getByLabelText('Goal'), ' Ship Factory ');
  await user.type(screen.getByLabelText('Brief'), ' Native graph ');
  await user.click(screen.getByRole('combobox', { name: 'Initial Factory project' }));
  await user.click(screen.getByRole('option', { name: '/repo' }));
	await user.click(screen.getByRole('checkbox', { name: 'Allow Factory agents to run commands in this project' }));
}

beforeEach(() => {
  useBetaFeatures.setState({ factory: true });
	vi.mocked(api.prepareSession).mockReset().mockResolvedValue({ platform: 'opencode', agents: [], commands: [], models: { models: [], hasProviders: false }, liveConnection: false });
	vi.mocked(api.sessionModels).mockReset().mockResolvedValue({ models: [], hasProviders: false });
  vi.mocked(api.factoryEpic).mockReset();
  vi.mocked(api.factoryEpics).mockReset();
  vi.mocked(api.factoryGraphTargets).mockReset().mockResolvedValue([]);
  vi.mocked(api.projects).mockReset();
  vi.mocked(api.createFactoryEpic).mockReset();
		vi.mocked(api.factoryClaimPlan).mockReset();
		vi.mocked(api.factoryMaterialize).mockReset();
		vi.mocked(api.reopenFactoryIssue).mockReset();
		vi.mocked(api.discussFactoryIssue).mockReset();
		vi.mocked(api.factoryControl).mockReset();
		vi.mocked(api.openFactoryControl).mockReset();
	vi.mocked(api.factoryIssues).mockReset();
	vi.mocked(api.factoryIssueComments).mockReset();
	vi.mocked(api.addFactoryIssueComment).mockReset();
  vi.mocked(api.factoryRemovedIssues).mockReset();
  vi.mocked(api.mutateFactoryGraph).mockReset();
	vi.mocked(api.factoryQueue).mockReset();
	vi.mocked(api.resolveFactoryRecoveryGate).mockReset();
	vi.mocked(api.resolveFactoryAuthorityGate).mockReset();
	vi.mocked(api.resolveFactoryProjectGate).mockReset();
  vi.mocked(api.factoryProposals).mockReset();
	vi.mocked(api.factoryPlanGate).mockReset();
		vi.mocked(api.factoryCloseMol).mockReset();
		vi.mocked(api.factoryCloseEpic).mockReset();
		vi.mocked(api.factorySetEpicPaused).mockReset();
  vi.mocked(api.factoryFormulas).mockReset();
  vi.mocked(api.validateFactoryFormula).mockReset();
  vi.mocked(api.previewFactoryFormula).mockReset();
  vi.mocked(api.saveFactoryFormula).mockReset();
  vi.mocked(api.factoryCapacityPolicy).mockReset();
  vi.mocked(api.setFactoryCapacityPolicy).mockReset();
	vi.mocked(api.factoryEpics).mockResolvedValue([]);
	vi.mocked(api.factoryQueue).mockResolvedValue([]);
	vi.mocked(api.factoryIssueComments).mockResolvedValue([]);
	vi.mocked(api.sessions).mockResolvedValue([]);
  vi.mocked(api.projects).mockResolvedValue([{ directory: '/repo', sessionCount: 1, messageCount: 1, totalTokensIn: 0, totalTokensOut: 0, lastUsed: 0 }]);
		vi.mocked(api.factoryCloseMol).mockResolvedValue(undefined);
	vi.mocked(api.factoryCloseEpic).mockResolvedValue(undefined);
	vi.mocked(api.factorySetEpicPaused).mockResolvedValue(undefined);
	vi.mocked(api.mutateFactoryGraph).mockResolvedValue(undefined);
	vi.mocked(api.factoryRemovedIssues).mockResolvedValue([]);
		vi.mocked(api.factoryClaimPlan).mockResolvedValue({} as never);
		vi.mocked(api.factoryMaterialize).mockResolvedValue({} as never);
		vi.mocked(api.reopenFactoryIssue).mockResolvedValue(undefined);
		vi.mocked(api.discussFactoryIssue).mockResolvedValue({ epicId: 'epic-1', platform: 'opencode', sessionId: 'control-session' });
		vi.mocked(api.factoryControl).mockResolvedValue(null);
		vi.mocked(api.openFactoryControl).mockResolvedValue({ epicId: 'epic-1', platform: 'opencode', sessionId: 'control-session' });
	vi.mocked(api.factoryProposals).mockResolvedValue([]);
	vi.mocked(api.resolveFactoryRecoveryGate).mockResolvedValue({ resolution: 'resume' } as never);
	vi.mocked(api.resolveFactoryAuthorityGate).mockResolvedValue({ resolution: 'approve' } as never);
	vi.mocked(api.resolveFactoryProjectGate).mockResolvedValue({ resolution: 'approved' } as never);
	vi.mocked(api.factoryFormula).mockResolvedValue({ id: 'ocman/tracer', version: 3, name: 'Tracer', source: workflowSource, hash: 'hash', sourceHash: 'source-hash', inputs: ['goal'], nodes: [{ key: 'plan', kind: 'plan' }], edges: [{ from: 'approval', to: 'plan' }], valid: true });
	vi.mocked(api.factoryFormulas).mockResolvedValue([{ id: 'ocman/tracer', version: 1, name: 'Tracer', source: 'name = "Tracer"\n', hash: 'hash', sourceHash: 'source-hash', inputs: ['goal'], nodes: [{ key: 'plan', kind: 'plan' }], edges: [], valid: true }]);
	vi.mocked(api.factoryCapacityPolicy).mockResolvedValue({ globalCapacity: 10, projectCapacity: 4, projectOverrides: { '/repo': 2 } });
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe('Factory interactions', () => {
	it('requires acknowledgement before approving a requested project', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpics).mockResolvedValue([{ id: 'epic-1', goal: 'Ship', status: 'open', initialProject: '/repo' }] as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'gate-1', epicId: 'epic-1', kind: 'gate', title: 'Project scope request', status: 'open', projectRequest: { issueId: 'gate-1', epicId: 'epic-1', attemptId: 'attempt-1', workId: 'work-1', requestedProject: '/shared', reason: 'Contract moved', resolution: 'open' } }] as never);
		renderFactory(<MemoryRouter><FactoryOverview /></MemoryRouter>);
		const approve = await screen.findByRole('button', { name: 'Approve and replan' });
		expect(approve).toBeDisabled();
		await user.click(screen.getByRole('checkbox', { name: 'Allow Factory agents to run commands in this project' }));
		await user.click(approve);
		await waitFor(() => expect(api.resolveFactoryProjectGate).toHaveBeenCalledWith('gate-1', 'approve', '', true));
	});
	it('rejects a requested project with durable feedback', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpics).mockResolvedValue([{ id: 'epic-1', goal: 'Ship', status: 'open', initialProject: '/repo' }] as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'gate-1', epicId: 'epic-1', kind: 'gate', title: 'Project scope request', status: 'open', projectRequest: { issueId: 'gate-1', epicId: 'epic-1', attemptId: 'attempt-1', workId: 'work-1', requestedProject: '/shared', reason: 'Contract moved', resolution: 'open' } }] as never);
		renderFactory(<MemoryRouter><FactoryOverview /></MemoryRouter>);
		const response = await screen.findByLabelText('Rejection response');
		await user.clear(response);
		await user.type(response, 'Keep the contract local.');
		await user.click(screen.getByRole('button', { name: 'Reject and resume' }));
		await waitFor(() => expect(api.resolveFactoryProjectGate).toHaveBeenCalledWith('gate-1', 'reject', 'Keep the contract local.', false));
	});
	it('asks the control session about failed work', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpics).mockResolvedValue([{ id: 'epic-1', goal: 'Ship', status: 'open', initialProject: '/repo' }] as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'issue-1', epicId: 'epic-1', kind: 'implementation', title: 'Transport', status: 'closed', outcome: 'failed', outcomeReason: 'merged branch' }] as never);
		renderFactory(<MemoryRouter initialEntries={['/factory/overview']}><Routes><Route path="/factory/overview" element={<FactoryOverview />} /><Route path="*" element={<LocationMarker />} /></Routes></MemoryRouter>);

		await user.click(await screen.findByRole('button', { name: 'Ask control session' }));
		await waitFor(() => expect(api.discussFactoryIssue).toHaveBeenCalledWith('epic-1', 'issue-1'));
		expect(await screen.findByText('/session/control-session?factoryEpic=epic-1')).toBeInTheDocument();
	});
  it('creates an epic and clears the form after success', async () => {
    const user = userEvent.setup();
    vi.mocked(api.createFactoryEpic).mockResolvedValue({ id: 'epic-1' } as never);
    renderFactory(<MemoryRouter><FactoryEpics /></MemoryRouter>);
    expect(screen.queryByLabelText('Goal')).not.toBeInTheDocument();
    await fillEpicForm(user);

    await user.click(screen.getByRole('button', { name: 'Create epic' }));

    await waitFor(() => expect(api.createFactoryEpic).toHaveBeenCalledWith({
      instantiationId: expect.any(String), goal: 'Ship Factory', brief: 'Native graph', initialProject: '/repo', acknowledgeLocalExecution: true,
    }));
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Create epic' })).not.toBeInTheDocument());
  });

	it('selects, acknowledges, and displays additional projects', async () => {
		const user = userEvent.setup();
		vi.mocked(api.projects).mockResolvedValue([
			{ directory: '/repo', sessionCount: 1, messageCount: 1, totalTokensIn: 0, totalTokensOut: 0, lastUsed: 0 },
			{ directory: '/docs', sessionCount: 1, messageCount: 1, totalTokensIn: 0, totalTokensOut: 0, lastUsed: 0 },
			{ directory: '/remote', remoteId: 'remote-1', sessionCount: 1, messageCount: 1, totalTokensIn: 0, totalTokensOut: 0, lastUsed: 0 },
		]);
		vi.mocked(api.createFactoryEpic).mockResolvedValue({ id: 'epic-1' } as never);
		renderFactory(<MemoryRouter><FactoryEpics /></MemoryRouter>);
		await fillEpicForm(user);
		expect(screen.queryByRole('option', { name: '/remote' })).not.toBeInTheDocument();
		await user.selectOptions(screen.getByRole('listbox', { name: 'Additional projects' }), '/docs');
		await user.click(screen.getByRole('button', { name: 'Create epic' }));
		expect(screen.getByRole('alert')).toHaveTextContent('Acknowledge local command execution in /docs.');
		await user.click(screen.getByRole('checkbox', { name: 'Allow Factory agents to run commands in /docs' }));
		await user.click(screen.getByRole('button', { name: 'Create epic' }));
		await waitFor(() => expect(api.createFactoryEpic).toHaveBeenCalledWith(expect.objectContaining({ projects: [{ path: '/docs', acknowledgeLocalExecution: true }] })));

		vi.mocked(api.factoryEpics).mockResolvedValue([{ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', projects: [{ path: '/repo', removable: false }, { path: '/docs', removable: true }] }] as never);
		renderFactory(<MemoryRouter><FactoryEpics /></MemoryRouter>);
		await screen.findByRole('link', { name: 'Ship Factory' });
		expect(within(screen.getAllByRole('listitem').at(-1)!).getByText('/docs')).toBeInTheDocument();
	});

  it('requires a selected Factory project and submits its canonical path', async () => {
    const user = userEvent.setup();
    renderFactory(<MemoryRouter><FactoryEpics /></MemoryRouter>);
    await user.click(screen.getByRole('button', { name: 'New epic' }));
    await user.type(screen.getByLabelText('Goal'), 'Ship Factory');
    await user.click(screen.getByRole('button', { name: 'Create epic' }));
    expect(screen.getByRole('alert')).toHaveTextContent('Select an initial Factory project.');

    await user.click(screen.getByRole('combobox', { name: 'Initial Factory project' }));
    await user.click(screen.getByRole('option', { name: '/repo' }));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
		await user.click(screen.getByRole('button', { name: 'Create epic' }));
		expect(screen.getByRole('alert')).toHaveTextContent('Acknowledge local command execution.');
		expect(api.createFactoryEpic).not.toHaveBeenCalled();
  });

  it('filters the epic inventory with its labelled toolbar', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpics).mockResolvedValue([
      { id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' },
      { id: 'epic-2', goal: 'Refresh docs', status: 'open', initialProject: '/banana-frontend' },
      { id: 'epic-3', goal: 'Retired work', status: 'closed', initialProject: '/repo' },
    ] as never);
    renderFactory(<MemoryRouter><FactoryEpics /></MemoryRouter>);
    expect(await screen.findByRole('link', { name: 'Ship Factory' })).toBeInTheDocument();
		expect(screen.getByRole('region', { name: 'Open epics' })).toBeInTheDocument();
		expect(screen.queryByRole('link', { name: 'Retired work' })).not.toBeInTheDocument();
		expect(screen.getByText('2 shown · 1 closed hidden')).toBeInTheDocument();
		const firstRow = screen.getByRole('link', { name: 'Ship Factory' }).closest('[role="listitem"]')!;
		expect(within(within(firstRow as HTMLElement).getByTestId('cell-project')).getByRole('link')).toHaveAttribute('href', '/project/%2Frepo');
		expect(within(firstRow as HTMLElement).getByTestId('epic-progress')).toHaveTextContent('0/0');
		expect(within(firstRow as HTMLElement).getByRole('progressbar')).toHaveAttribute('max', '1');

    await user.type(screen.getByLabelText('Find epics'), 'banfron');
    expect(await screen.findByRole('link', { name: 'Refresh docs' })).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Ship Factory' })).not.toBeInTheDocument();

		await user.clear(screen.getByLabelText('Find epics'));
		await user.selectOptions(screen.getByLabelText('Epic status'), 'all');
		expect(await screen.findByRole('link', { name: 'Retired work' })).toBeInTheDocument();
		expect(screen.getByText('3 shown · 1 closed')).toBeInTheDocument();
		expect(screen.getByRole('region', { name: 'Closed epics' })).toBeInTheDocument();
		await user.selectOptions(screen.getByLabelText('Epic status'), 'closed');
		expect(screen.getByRole('link', { name: 'Retired work' })).toBeInTheDocument();
		expect(screen.queryByRole('link', { name: 'Refresh docs' })).not.toBeInTheDocument();
		await user.selectOptions(screen.getByLabelText('Epic status'), 'all');
		await user.selectOptions(screen.getByLabelText('Epic project'), '/banana-frontend');
		expect(screen.getByRole('link', { name: 'Refresh docs' })).toBeInTheDocument();
		expect(screen.queryByRole('link', { name: 'Ship Factory' })).not.toBeInTheDocument();
  });

  it('offers user decisions for a ready workflow approval', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpics).mockResolvedValue([{ id: 'epic', goal: 'Ship', status: 'open', initialProject: '/repo' }] as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'release', epicId: 'epic', title: 'Release approval', kind: 'approval', status: 'open', dispatchState: 'ready', workflow: { key: 'release', kind: 'approval', prompt: 'Review the check results.' } }] as never);
    renderFactory(<MemoryRouter><FactoryOverview /></MemoryRouter>);
    await user.click(await screen.findByRole('button', { name: 'Approve step' }));
    expect(api.mutateFactoryGraph).toHaveBeenCalledWith('epic', { action: 'approve_step', issueId: 'release' });
    vi.mocked(api.mutateFactoryGraph).mockRejectedValueOnce(new Error('not ready'));
    await user.click(screen.getByRole('button', { name: 'Reject step' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not record workflow approval');
  });

  it('lists every actionable gate and live prompt in the action inbox', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpics).mockResolvedValue([
      { id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', planGate: { issueId: 'epic-1.2', proposalRevision: 3, proposalHash: 'abc', resolution: 'open' } },
      { id: 'epic-2', goal: 'Refresh docs', status: 'open', initialProject: '/docs', attempts: [{ id: 'plan-attempt', workId: 'epic-2.1', phase: 'active', session: { platform: 'opencode', id: 'plan-session' } }] },
    ] as never);
    vi.mocked(api.factoryIssues).mockImplementation((id) => Promise.resolve(id === 'epic-1' ? [
      { id: 'epic-1.5', epicId: 'epic-1', kind: 'gate', title: 'Recovery', status: 'open', recovery: { issueId: 'epic-1.5', epicId: 'epic-1', attemptId: 'a1', workId: 'epic-1.4', question: 'Tests fail. Continue?', reason: 'vitest exited 1', choices: ['Skip tests', 'Fix tests'], resolution: 'open' } },
			{ id: 'epic-1.9', epicId: 'epic-1', kind: 'gate', title: 'Pending recovery', status: 'open', recovery: { issueId: 'epic-1.9', epicId: 'epic-1', attemptId: 'a2', workId: 'epic-1.4', question: 'Delivery failed', reason: 'session unavailable', choices: ['Use A'], response: 'Use A', resolution: 'resume_pending' } },
      { id: 'epic-1.6', epicId: 'epic-1', kind: 'gate', title: 'Authority', status: 'open', authority: { issueId: 'epic-1.6', epicId: 'epic-1', attemptId: 'a1', workId: 'epic-1.4', requestId: 'req', permission: 'bash', target: 'rm -rf dist', resolution: 'open' } },
	  { id: 'epic-1.8', epicId: 'epic-1', kind: 'gate', title: 'Pending authority', status: 'open', authority: { issueId: 'epic-1.8', epicId: 'epic-1', attemptId: 'a2', workId: 'epic-1.4', requestId: 'req-2', permission: 'external_directory', target: '/outside', resolution: 'approve_pending' } },
      { id: 'epic-1.7', epicId: 'epic-1', kind: 'gate', title: 'Resolved', status: 'closed', recovery: { issueId: 'epic-1.7', resolution: 'resume', choices: [] } },
    ] : []) as never);
		vi.mocked(api.sessions).mockResolvedValue([{ id: 'plan-session', title: 'Plan docs', status: 'waiting', pendingQuestion: true, pendingPermission: false }, { id: 'permission-session', title: 'Approve deploy', status: 'waiting', pendingQuestion: false, pendingPermission: true }] as never);
		vi.mocked(api.factoryQueue).mockResolvedValue([{ id: 'epic-1.10', epicId: 'epic-1', title: 'Deploy', project: '/repo', state: 'running', session: { platform: 'opencode', id: 'permission-session' } }] as never);
    renderFactory(<MemoryRouter><FactoryOverview /></MemoryRouter>);

		const inbox = await screen.findByRole('region', { name: 'Needs attention actions' });
		expect(inbox).toHaveTextContent('Ship Factory');
		expect(inbox).toHaveTextContent('epic-1.2');
		expect(within(inbox).getByText('Recovery')).toBeInTheDocument();
    expect(within(inbox).getByRole('link', { name: 'Review plan' })).toHaveAttribute('href', '/factory/epics/epic-1');
    expect(within(inbox).getByText('Tests fail. Continue?')).toBeInTheDocument();
    expect(within(inbox).getByText('Allow bash on rm -rf dist?')).toBeInTheDocument();
		expect(within(inbox).getByText('Allow external_directory on /outside?')).toBeInTheDocument();
		expect(within(inbox).getByRole('button', { name: 'Retry approve' })).toBeInTheDocument();
		expect(within(inbox).getByRole('button', { name: 'Retry resume' })).toBeInTheDocument();
    expect(within(inbox).queryByText('Resolved')).not.toBeInTheDocument();
		expect(within(inbox).getByText('Agent is waiting for you: Plan docs')).toBeInTheDocument();
		expect(within(inbox).getAllByRole('link', { name: 'Answer in session' }).some((link) => link.getAttribute('href') === '/session/plan-session')).toBe(true);

		await user.selectOptions(screen.getByLabelText('Action type'), 'permission');
		expect(within(inbox).getByText('Allow bash on rm -rf dist?')).toBeInTheDocument();
		expect(within(inbox).getByText('Agent is waiting for you: Approve deploy')).toBeInTheDocument();
		expect(within(inbox).queryByText('Tests fail. Continue?')).not.toBeInTheDocument();
		await user.type(screen.getByLabelText('Find actions'), 'otie');
		expect(within(inbox).getByText('Allow external_directory on /outside?')).toBeInTheDocument();
		expect(within(inbox).queryByText('Allow bash on rm -rf dist?')).not.toBeInTheDocument();
		await user.clear(screen.getByLabelText('Find actions'));
		await user.selectOptions(screen.getByLabelText('Action type'), 'all');

    await user.selectOptions(screen.getByLabelText('Recovery response for epic-1.5'), 'Fix tests');
		await user.click(within(inbox).getByRole('button', { name: 'Resume' }));
		await waitFor(() => expect(api.resolveFactoryRecoveryGate).toHaveBeenCalledWith('epic-1.5', 'resume', 'Fix tests'));
    await user.click(within(inbox).getByRole('button', { name: 'Reject' }));
    await waitFor(() => expect(api.resolveFactoryAuthorityGate).toHaveBeenCalledWith('epic-1.6', 'reject'));
  });

	it('links a recovery gate to its original stuck session', async () => {
		vi.mocked(api.factoryEpics).mockResolvedValue([{ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', attempts: [{ id: 'a1', workId: 'work', session: { platform: 'r-owner:opencode', id: 'stuck-session' } }, { id: 'a2', workId: 'work', session: { platform: 'r-owner:opencode', id: 'new-session' } }] }] as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'gate', epicId: 'epic-1', kind: 'gate', title: 'Recovery', status: 'open', recovery: { issueId: 'gate', epicId: 'epic-1', attemptId: 'a1', workId: 'work', question: 'Which API?', choices: ['A'], resolution: 'open' } }] as never);
		renderFactory(<MemoryRouter><FactoryOverview /></MemoryRouter>);
		expect(await screen.findByRole('link', { name: 'Inspect recovery session' })).toHaveAttribute('href', '/session/stuck-session?factoryEpic=epic-1');
	});

	it('keeps a failed recovery delivery actionable and removes it after success', async () => {
		const user = userEvent.setup();
		let resolution = 'open';
		vi.mocked(api.factoryEpics).mockResolvedValue([{ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' }] as never);
		vi.mocked(api.factoryIssues).mockImplementation(() => Promise.resolve(resolution === 'resume' ? [] : [{ id: 'epic-1.5', epicId: 'epic-1', kind: 'gate', title: 'Recovery', status: 'open', recovery: { issueId: 'epic-1.5', epicId: 'epic-1', attemptId: 'a1', workId: 'epic-1.4', question: 'Which API?', reason: 'Unsafe to guess', choices: ['Use A'], response: resolution === 'resume_pending' ? 'Use A' : undefined, resolution } }]) as never);
		vi.mocked(api.resolveFactoryRecoveryGate)
			.mockImplementationOnce(async () => { resolution = 'resume_pending'; throw new Error('deliver Factory recovery response: session unavailable'); })
			.mockImplementationOnce(async () => { resolution = 'resume'; return { resolution } as never; });
		renderFactory(<MemoryRouter><FactoryOverview /></MemoryRouter>);

		await user.click(await screen.findByRole('button', { name: 'Resume' }));
		expect(await screen.findByRole('alert')).toHaveTextContent('session unavailable');
		const retry = await screen.findByRole('button', { name: 'Retry resume' });
		expect(screen.getByText('Which API?')).toBeInTheDocument();

		await user.click(retry);
		await waitFor(() => expect(screen.queryByText('Which API?')).not.toBeInTheDocument());
	});

  it('shows claim progress and opens the planning session when ready', async () => {
    const user = userEvent.setup();
    let releaseClaim!: () => void;
    let claimed = false;
    const claimReady = new Promise<void>((resolve) => { releaseClaim = resolve; });
    vi.mocked(api.factoryEpics).mockResolvedValue([
      { id: 'epic-1', goal: 'Routines', status: 'open', initialProject: '/repo' },
    ] as never);
    vi.mocked(api.factoryIssues).mockImplementation(() => Promise.resolve(claimed ? [] : [
      { id: 'epic-1.1', epicId: 'epic-1', kind: 'plan', title: 'Plan: routines', status: 'open', dispatchState: 'ready' },
    ]) as never);
    const session = { platform: 'opencode', id: 'planning-session' };
    vi.mocked(api.factoryClaimPlan).mockImplementation(async () => {
      await claimReady;
      claimed = true;
      return { attempt: { id: 'attempt-1', workId: 'epic-1.1', phase: 'active', session }, session } satisfies FactoryClaimedPlan;
    });
    renderFactory(<MemoryRouter><Routes><Route path="/" element={<FactoryOverview />} /><Route path="/session/:id" element={<LocationMarker />} /></Routes></MemoryRouter>);

    const inbox = await screen.findByRole('region', { name: 'Needs attention actions' });
    await user.click(within(inbox).getByRole('button', { name: 'Claim plan' }));

    await waitFor(() => expect(api.factoryClaimPlan).toHaveBeenCalledWith('epic-1', 'epic-1.1'));
    expect(within(inbox).getByRole('button', { name: 'Claiming plan…' })).toBeDisabled();
    expect(screen.queryByText('/session/planning-session?factoryEpic=epic-1')).not.toBeInTheDocument();
    releaseClaim();
    expect(await screen.findByText('/session/planning-session?factoryEpic=epic-1')).toBeInTheDocument();
  });

  it('approves a Plan without leaving its planning session', async () => {
    const user = userEvent.setup();
		vi.mocked(api.sessionModels).mockResolvedValue({ hasProviders: true, models: [{ provider: 'openai', model: 'gpt-6-astra' }, { provider: 'openai', model: 'gpt-5.6-sol' }, { provider: 'anthropic', model: 'claude-sonnet-4' }] });
    vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Routines', status: 'open', initialProject: '/repo', attempts: [{ id: 'attempt-1', workId: 'epic-1.1', phase: 'active', session: { platform: 'opencode', id: 'planning-session' } }], planGate: { issueId: 'epic-1.2', proposalRevision: 2, proposalHash: 'hash-2', resolution: 'open' } } as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'epic-1.3', epicId: 'epic-1', kind: 'materialization', title: 'Materialize', status: 'open' }] as never);
    vi.mocked(api.factoryPlanGate).mockImplementation(async () => {
      vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', attempts: [{ session: { platform: 'opencode', id: 'implementation-session' } }], planGate: { resolution: 'approved' } } as never);
      vi.mocked(api.factoryIssues).mockResolvedValue([]);
      return { resolution: 'approved' } as never;
    });
    renderFactory(<MemoryRouter><FactoryPlanApproval epicID="epic-1" platformID="opencode" sessionID="planning-session" /></MemoryRouter>);

    expect(await screen.findByText('Approval starts implementation.')).toBeInTheDocument();
		await waitFor(() => expect(screen.getByRole('combobox', { name: 'Implementation model' })).toHaveTextContent('openai/gpt-5.6-sol'));
		await user.click(screen.getByRole('combobox', { name: 'Implementation model' }));
		await user.keyboard('sonnet');
		await user.click(await screen.findByRole('option', { name: /claude-sonnet-4/ }));
    await user.click(screen.getByRole('button', { name: 'Approve plan' }));

    await waitFor(() => expect(api.factoryPlanGate).toHaveBeenCalledWith('epic-1', 'approve', { expectedRevision: 2, expectedHash: 'hash-2', feedback: undefined, implementationModel: 'anthropic/claude-sonnet-4' }));
    expect(await screen.findByText("Plan approved. We're starting work.")).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Approve plan' })).not.toBeInTheDocument();
    expect(api.factoryMaterialize).not.toHaveBeenCalled();
  });

  it('does not show Plan approval in an unrelated session', async () => {
    vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Routines', status: 'open', initialProject: '/repo', attempts: [{ id: 'attempt-1', workId: 'epic-1.1', phase: 'active', session: { platform: 'opencode', id: 'planning-session' } }], planGate: { issueId: 'epic-1.2', proposalRevision: 2, proposalHash: 'hash-2', resolution: 'open' } } as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([]);
    renderFactory(<MemoryRouter><FactoryPlanApproval epicID="epic-1" platformID="remote-agent" sessionID="planning-session" /></MemoryRouter>);

    await waitFor(() => expect(api.factoryEpic).toHaveBeenCalledWith('epic-1', expect.any(AbortSignal)));
    expect(screen.queryByRole('button', { name: 'Approve plan' })).not.toBeInTheDocument();
  });

  it('shows a retry when Plan approval cannot load', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpic).mockRejectedValue(new Error('unavailable'));
    vi.mocked(api.factoryIssues).mockResolvedValue([]);
    renderFactory(<MemoryRouter><FactoryPlanApproval epicID="epic-1" platformID="opencode" sessionID="planning-session" /></MemoryRouter>);

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('Could not load plan approval.');
    await user.click(within(alert).getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(api.factoryEpic).toHaveBeenCalledTimes(2));
  });

  it('keeps inline Plan approval retryable when materialization fails', async () => {
    const user = userEvent.setup();
    const session = { platform: 'opencode', id: 'planning-session' };
    vi.mocked(api.factoryEpic)
      .mockResolvedValueOnce({ id: 'epic-1', goal: 'Routines', status: 'open', initialProject: '/repo', attempts: [{ id: 'attempt-1', workId: 'epic-1.1', phase: 'active', session }], planGate: { issueId: 'epic-1.2', proposalRevision: 2, proposalHash: 'hash-2', resolution: 'open' } } as never)
      .mockResolvedValue({ id: 'epic-1', goal: 'Routines', status: 'open', initialProject: '/repo', attempts: [{ id: 'attempt-1', workId: 'epic-1.1', phase: 'terminal', session }], planGate: { issueId: 'epic-1.2', proposalRevision: 2, proposalHash: 'hash-2', resolution: 'approved' } } as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'epic-1.3', epicId: 'epic-1', kind: 'materialization', title: 'Materialize', status: 'open' }] as never);
    vi.mocked(api.factoryPlanGate).mockRejectedValueOnce(new Error('Could not materialize plan')).mockResolvedValue({ resolution: 'approved' } as never);
    renderFactory(<MemoryRouter><FactoryPlanApproval epicID="epic-1" platformID="opencode" sessionID="planning-session" /></MemoryRouter>);

    await user.click(await screen.findByRole('button', { name: 'Approve plan' }));

    expect(await screen.findByRole('alert')).toHaveTextContent('Could not materialize plan');
    expect(screen.queryByText("Plan approved. We're starting work.")).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Approve plan' }));
    expect(await screen.findByText("Plan approved. We're starting work.")).toBeInTheDocument();
    expect(api.factoryPlanGate).toHaveBeenCalledTimes(2);
    expect(api.factoryMaterialize).not.toHaveBeenCalled();
  });

  it('refreshes planning work after a failed claim', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpics).mockResolvedValue([
      { id: 'epic-1', goal: 'Routines', status: 'open', initialProject: '/repo' },
    ] as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([
      { id: 'epic-1.1', epicId: 'epic-1', kind: 'plan', title: 'Plan: routines', status: 'open', dispatchState: 'ready' },
    ] as never);
    vi.mocked(api.factoryClaimPlan).mockRejectedValue(new Error('Planning Session could not be launched'));
    renderFactory(<MemoryRouter><FactoryOverview /></MemoryRouter>);

    await user.click(await screen.findByRole('button', { name: 'Claim plan' }));

    expect(await screen.findByRole('alert')).toHaveTextContent('Planning Session could not be launched');
    await waitFor(() => expect(api.factoryIssues).toHaveBeenCalledTimes(2));
  });

  it.each(['task', 'delivery'])('surfaces exhausted %s work, unmaterialized plans, and stuck epics with an unblocking action', async (kind) => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpics).mockResolvedValue([
      { id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', planGate: { issueId: 'epic-1.2', proposalRevision: 1, proposalHash: 'abc', resolution: 'approved' }, progress: { requiredTotal: 4, requiredSucceeded: 3, optionalOpen: 0, closureBlockers: ['Remove dead helpers'], stuck: true } },
      { id: 'epic-2', goal: 'Refresh docs', status: 'open', initialProject: '/docs', planGate: { issueId: 'epic-2.2', proposalRevision: 1, proposalHash: 'def', resolution: 'approved' }, progress: { requiredTotal: 4, requiredSucceeded: 2, optionalOpen: 0, closureBlockers: ['materialization: Refresh docs'], stuck: false } },
      { id: 'epic-3', goal: 'Mystery', status: 'open', initialProject: '/x', progress: { requiredTotal: 2, requiredSucceeded: 1, optionalOpen: 0, closureBlockers: ['Dependent task'], stuck: true } },
      { id: 'epic-4', goal: 'Rejected', status: 'closed', initialProject: '/y', progress: { requiredTotal: 1, requiredSucceeded: 0, optionalOpen: 0, closureBlockers: ['Cancelled'] } },
    ] as never);
    vi.mocked(api.factoryIssues).mockImplementation((id) => Promise.resolve(({
      'epic-1': [
        { id: 'epic-1.4', epicId: 'epic-1', kind, title: 'Remove dead helpers', status: 'closed', outcome: 'failed', outcomeReason: 'Implementation Session could not be launched: no supported Factory delivery remote', retryAttempts: 4, dispatchState: 'completed' },
        { id: 'epic-1.5', epicId: 'epic-1', kind: 'task', title: 'Done', status: 'closed', outcome: 'succeeded', dispatchState: 'completed' },
      ],
      'epic-2': [{ id: 'epic-2.3', epicId: 'epic-2', kind: 'materialization', title: 'materialization: Refresh docs', status: 'open', dispatchState: 'ready' }],
      'epic-3': [{ id: 'epic-3.2', epicId: 'epic-3', kind: 'task', title: 'Dependent task', status: 'open', dispatchState: 'terminally_blocked' }],
      'epic-4': [{ id: 'epic-4.1', epicId: 'epic-4', kind: 'task', title: 'Cancelled', status: 'closed', outcome: 'cancelled', dispatchState: 'completed' }],
    } as Record<string, unknown[]>)[id] ?? []) as never);
    renderFactory(<MemoryRouter><FactoryOverview /></MemoryRouter>);

    const inbox = await screen.findByRole('region', { name: 'Needs attention actions' });
    expect(within(inbox).getByText('Work failed after 4 attempts')).toBeInTheDocument();
    expect(within(inbox).getByText('Implementation Session could not be launched: no supported Factory delivery remote')).toBeInTheDocument();
    const guidanceTrigger = within(inbox).getByRole('button', { name: 'How to resolve' });
    const guidance = within(inbox).getByText(/Add a GitHub or Forgejo git remote/).closest('[popover]');
    expect(guidanceTrigger).toHaveAttribute('popovertarget', guidance?.id);
    expect(guidance).toHaveAttribute('popover', 'auto');
    expect(within(inbox).getByText('Plan approved, no work graph yet')).toBeInTheDocument();
		expect(within(inbox).getByText('Blocked: a prerequisite failed')).toBeInTheDocument();
		expect(within(inbox).getByText('Dispatch: cannot proceed because a prerequisite failed.')).toBeInTheDocument();
		expect(within(inbox).getAllByRole('button', { name: 'Ask control session' })).toHaveLength(2);
		// The epic with a failed row is not double-reported as blocked; closed epics never appear.
    expect(within(inbox).queryByText('Cancelled')).not.toBeInTheDocument();

    await user.click(within(inbox).getByRole('button', { name: 'Reopen' }));
    await waitFor(() => expect(api.reopenFactoryIssue).toHaveBeenCalledWith('epic-1', 'epic-1.4'));
    let finishMaterialize = () => {};
    vi.mocked(api.factoryMaterialize).mockReturnValueOnce(new Promise((resolve) => { finishMaterialize = () => resolve(undefined as never); }));
    await user.click(within(inbox).getByRole('button', { name: 'Materialize plan' }));
    await waitFor(() => expect(api.factoryMaterialize).toHaveBeenCalledWith('epic-2', 'epic-2.3'));
    // The request is slow; the button has to say it is working.
    expect(await within(inbox).findByRole('button', { name: 'Materializing…' })).toBeDisabled();
    finishMaterialize();
    await waitFor(() => expect(within(inbox).getByRole('button', { name: 'Materialize plan' })).toBeEnabled());
  });

  it.each(['open', 'paused'])('shows running implementation and planning work in an %s epic with live session status', async (status) => {
    vi.mocked(api.factoryEpics).mockResolvedValue([
      { id: 'epic-1', goal: 'Ship Factory', status, initialProject: '/repo', attempts: [{ id: 'plan-attempt', workId: 'epic-1.1', phase: 'active', session: { platform: 'opencode', id: 'plan-session' } }, { id: 'old-attempt', workId: 'epic-1.1', phase: 'terminal', session: { platform: 'opencode', id: 'old-session' } }] },
    ] as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'epic-1.1', epicId: 'epic-1', kind: 'plan', title: 'Plan', status: 'open', dispatchState: 'ready' }] as never);
    vi.mocked(api.factoryQueue).mockResolvedValue([
      { id: 'epic-1.4', epicId: 'epic-1', title: 'Implement controls', project: '/repo', state: 'running', attemptId: 'a1', session: { platform: 'opencode', id: 'impl-session' } },
      { id: 'epic-1.6', epicId: 'epic-1', title: 'Finish handoff', project: '/repo', state: 'running', attemptId: 'a2', session: { platform: 'opencode', id: 'settled-session' } },
      { id: 'epic-1.5', epicId: 'epic-1', title: 'Next up', project: '/repo', state: 'ready' },
    ] as never);
    vi.mocked(api.sessions).mockResolvedValue([
      { id: 'impl-session', title: 'Implement', status: 'busy', pendingQuestion: false, pendingPermission: false },
      { id: 'settled-session', title: 'Settled turn', status: 'done', pendingQuestion: false, pendingPermission: false },
    ] as never);
    renderFactory(<MemoryRouter><FactoryOverview /></MemoryRouter>);

		const live = await screen.findByRole('region', { name: 'In progress work items' });
		expect(within(live).getByText('Planning')).toBeInTheDocument();
		expect(live).toHaveTextContent('Ship Factory');
		expect(live).toHaveTextContent('epic-1.1');
		expect(live).toHaveTextContent('epic-1.4');
    expect(within(live).getByText('Implement controls')).toBeInTheDocument();
    expect(within(live).queryByText('Next up')).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Claim plan' })).not.toBeInTheDocument();
    expect(within(live).getAllByRole('link', { name: /Open session/ })).toHaveLength(3);
    expect(await within(live).findByText('Busy')).toBeInTheDocument();
    expect(within(live).getByText('Finish handoff').closest('[role="listitem"]')).toHaveTextContent('running');
    expect(within(live).queryByText('Done')).not.toBeInTheDocument();
    expect(screen.getByText('Nothing needs your attention.')).toBeInTheDocument();
  });

  it('keeps paused epic permission and question prompts actionable', async () => {
    vi.mocked(api.factoryEpics).mockResolvedValue([
      { id: 'paused-epic', goal: 'Paused goal', status: 'paused', initialProject: '/repo', attempts: [{ id: 'paused-plan', workId: 'paused-epic.1', phase: 'active', session: { platform: 'opencode', id: 'paused-plan-session' } }] },
    ] as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([]);
    vi.mocked(api.factoryQueue).mockResolvedValue([
      { id: 'paused-epic.2', epicId: 'paused-epic', title: 'Paused implementation', project: '/repo', state: 'running', attemptId: 'paused-impl', session: { platform: 'opencode', id: 'paused-impl-session' } },
    ] as never);
    vi.mocked(api.sessions).mockResolvedValue([
      { id: 'paused-plan-session', title: 'Paused planner', status: 'waiting', pendingQuestion: true },
      { id: 'paused-impl-session', title: 'Paused implementer', status: 'waiting', pendingPermission: true },
    ] as never);
    renderFactory(<MemoryRouter><FactoryOverview /></MemoryRouter>);

    const inbox = await screen.findByRole('region', { name: 'Needs attention actions' });
    expect(within(inbox).getByText('Agent is waiting for you: Paused planner')).toBeInTheDocument();
    expect(within(inbox).getByText('Agent is waiting for you: Paused implementer')).toBeInTheDocument();
    expect(within(inbox).getAllByRole('link', { name: 'Answer in session' }).map((link) => link.getAttribute('href'))).toEqual(['/session/paused-impl-session', '/session/paused-plan-session']);
  });

  it.each(['prepared', 'active', 'stopping'])('hides closed epic work with a %s attempt from live work and agent prompts', async (phase) => {
    vi.mocked(api.factoryIssues).mockResolvedValue([]);
    vi.mocked(api.factoryEpics).mockResolvedValue([
      { id: 'closed-epic', goal: 'Closed goal', status: 'closed', initialProject: '/repo', attempts: [{ id: 'closed-plan', workId: 'closed-epic.1', phase, session: { platform: 'opencode', id: 'closed-plan-session' } }] },
      { id: 'open-epic', goal: 'Open goal', status: 'open', initialProject: '/repo' },
    ] as never);
    vi.mocked(api.factoryQueue).mockResolvedValue([
      { id: 'closed-epic.2', epicId: 'closed-epic', title: 'Closed implementation', project: '/repo', state: 'running', attemptId: 'closed-impl', session: { platform: 'opencode', id: 'closed-impl-session' } },
      { id: 'open-epic.1', epicId: 'open-epic', title: 'Open implementation', project: '/repo', state: 'running', attemptId: 'open-impl', session: { platform: 'opencode', id: 'open-impl-session' } },
    ] as never);
    vi.mocked(api.sessions).mockResolvedValue([
      { id: 'closed-plan-session', title: 'Closed planner', status: 'waiting', pendingQuestion: true },
      { id: 'closed-impl-session', title: 'Closed implementer', status: 'waiting', pendingPermission: true },
    ] as never);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(<QueryClientProvider client={client}><MemoryRouter><FactoryOverview /></MemoryRouter></QueryClientProvider>);

    const live = await screen.findByRole('region', { name: 'In progress work items' });
    expect(within(live).getByText('Open implementation')).toBeInTheDocument();
    expect(within(live).queryByText('Closed implementation')).not.toBeInTheDocument();
    expect(within(live).queryByText('Planning')).not.toBeInTheDocument();
    expect(within(live).getAllByRole('link', { name: /Open session/ })).toHaveLength(1);
    await waitFor(() => expect(api.sessions).toHaveBeenCalled());
    expect(screen.queryByRole('link', { name: 'Answer in session' })).not.toBeInTheDocument();

    act(() => client.setQueryData(['factory-epics'], [
      { id: 'closed-epic', goal: 'Closed goal', status: 'closed', initialProject: '/repo' },
      { id: 'open-epic', goal: 'Open goal', status: 'closed', initialProject: '/repo' },
    ]));
    expect(await screen.findByText('No agents are working right now.')).toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'In progress work items' })).not.toBeInTheDocument();
  });

  it('opens the issue drawer from action inbox and live work rows', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpics).mockResolvedValue([{ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' }] as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([
      { id: 'epic-1.1', epicId: 'epic-1', kind: 'plan', title: 'Plan: ship', status: 'open', dispatchState: 'ready', description: 'Plan the work' },
      { id: 'epic-1.4', epicId: 'epic-1', kind: 'task', title: 'Implement controls', status: 'in_progress', dispatchState: 'running', description: 'Build the controls' },
    ] as never);
    vi.mocked(api.factoryQueue).mockResolvedValue([{ id: 'epic-1.4', epicId: 'epic-1', title: 'Implement controls', repository: '/repo', state: 'running', attemptId: 'a1', session: { platform: 'opencode', id: 'impl-session' } }] as never);
    vi.mocked(api.factoryIssueComments).mockResolvedValue([]);
    renderFactory(<MemoryRouter><FactoryOverview /></MemoryRouter>);

    await user.click(await screen.findByRole('button', { name: 'Open issue epic-1.1' }));
    expect(screen.getByRole('dialog', { name: 'Issue epic-1.1' })).toHaveTextContent('Plan the work');
    await user.click(screen.getByRole('button', { name: 'Close issue details' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: 'Open issue epic-1.4' }));
    expect(screen.getByRole('dialog', { name: 'Issue epic-1.4' })).toHaveTextContent('Build the controls');
  });

  it('creates an epic from the selected immutable Formula revision', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryFormulas).mockResolvedValue([{ id: 'custom/team', version: 2, name: 'Team', source: '', hash: 'hash', sourceHash: 'source-hash', inputs: [], nodes: [], edges: [], valid: true }] as never);
    vi.mocked(api.createFactoryEpic).mockResolvedValue({ id: 'epic-1' } as never);
    renderFactory(<MemoryRouter><FactoryEpics /></MemoryRouter>);
    await fillEpicForm(user);
    await user.selectOptions(screen.getByLabelText('Formula'), 'custom/team@2');
    await user.click(screen.getByRole('button', { name: 'Create epic' }));
    await waitFor(() => expect(api.createFactoryEpic).toHaveBeenCalledWith(expect.objectContaining({ formulaId: 'custom/team', formulaRevision: 2 })));
  });

  it('explains every epic input and the selected Formula', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryFormulas).mockResolvedValue([{ id: 'custom/team', version: 2, name: 'Team', source: '', hash: 'hash', sourceHash: 'source-hash', inputs: [], nodes: [{ key: 'plan', kind: 'plan' }, { key: 'review', kind: 'gate' }], edges: [{ from: 'review', to: 'plan', type: 'blocks' }], valid: true }] as never);
    renderFactory(<MemoryRouter><FactoryEpics /></MemoryRouter>);
    await user.click(screen.getByRole('button', { name: 'New epic' }));

    expect(await screen.findByText('A short clear title for the outcome this Factory work should deliver.')).toBeInTheDocument();
    expect(screen.getByText('Optional context, constraints, and decisions for the planning work.')).toBeInTheDocument();
    expect(screen.getByText('The local project where Factory starts work. Commands run on this machine.')).toBeInTheDocument();
    expect(screen.getByText('Defines the initial work graph. Formula revisions are immutable.')).toBeInTheDocument();
    expect(screen.getByText('Creates a plan, waits for approval, then materializes the approved plan.')).toBeInTheDocument();

    await screen.findByRole('option', { name: 'Team · custom/team@2' });
    await user.selectOptions(screen.getByLabelText('Formula'), 'custom/team@2');
    expect(screen.getByText('Creates plan (plan) and review (gate); review blocks plan.')).toBeInTheDocument();
  });

  it('reuses the instantiation ID when a failed create is retried unchanged', async () => {
    const user = userEvent.setup();
    const randomUUID = vi.spyOn(crypto, 'randomUUID').mockReturnValue('00000000-0000-0000-0000-000000000001');
    vi.mocked(api.createFactoryEpic).mockRejectedValueOnce(new Error('try again')).mockResolvedValue({ id: 'epic-1' } as never);
    renderFactory(<MemoryRouter><FactoryEpics /></MemoryRouter>);
    await fillEpicForm(user);

    await user.click(screen.getByRole('button', { name: 'Create epic' }));
    await screen.findByRole('alert');
    await user.click(screen.getByRole('button', { name: 'Create epic' }));

    await waitFor(() => expect(api.createFactoryEpic).toHaveBeenCalledTimes(2));
    expect(vi.mocked(api.createFactoryEpic).mock.calls[0][0].instantiationId).toBe('00000000-0000-0000-0000-000000000001');
    expect(vi.mocked(api.createFactoryEpic).mock.calls[1][0].instantiationId).toBe('00000000-0000-0000-0000-000000000001');
    expect(randomUUID).toHaveBeenCalledTimes(1);
  });

  it('creates an epic when randomUUID is unavailable on plain HTTP', async () => {
    const user = userEvent.setup();
    vi.stubGlobal('crypto', { getRandomValues: crypto.getRandomValues.bind(crypto) });
    vi.mocked(api.createFactoryEpic).mockResolvedValue({ id: 'epic-1' } as never);
    renderFactory(<MemoryRouter><FactoryEpics /></MemoryRouter>);
    await fillEpicForm(user);

    await user.click(screen.getByRole('button', { name: 'Create epic' }));

    await waitFor(() => expect(api.createFactoryEpic).toHaveBeenCalledWith(expect.objectContaining({ instantiationId: expect.any(String) })));
  });

  it('shows poured issues in a read-only status board and opens their details', async () => {
    const user = userEvent.setup();
		const pouredIssues = [
			{ id: 'issue-1', epicId: 'epic-1', kind: 'mol', title: 'Child Formula', status: 'open', formulaId: 'custom/child', formulaVersion: 1, formulaHash: 'child-hash', bindings: { goal: 'Ship Factory' } },
			{ id: 'issue-2', epicId: 'epic-1', kind: 'task', title: 'Blocked work', status: 'blocked' },
			{ id: 'issue-3', epicId: 'epic-1', kind: 'task', title: 'Active work', status: 'in_progress' },
			{ id: 'issue-4', epicId: 'epic-1', kind: 'task', title: 'Finished work', status: 'closed' },
			{ id: 'issue-5', epicId: 'epic-1', kind: 'task', title: 'Deferred work', status: 'deferred' },
			{ id: 'issue-6', epicId: 'epic-1', kind: 'task', title: 'Backlog work', status: 'open' },
		];
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', projects: [{ path: '/repo', removable: false }, { path: '/docs', removable: true }] } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue(pouredIssues as never);
    renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);

		expect(await screen.findByText('Projects')).toBeInTheDocument();
		expect(screen.getByText('Projects').nextElementSibling).toHaveTextContent('/repo, /docs');

    expect(await screen.findByLabelText('Epic issues by status')).toBeInTheDocument();
		expect(within(screen.getByRole('region', { name: 'Open issues' })).getByText('Backlog work')).toBeInTheDocument();
    expect(screen.queryByText('Child Formula')).not.toBeInTheDocument();
    expect(within(screen.getByRole('region', { name: 'Blocked issues' })).getByText('Blocked work')).toBeInTheDocument();
    expect(within(screen.getByRole('region', { name: 'In progress issues' })).getByText('Active work')).toBeInTheDocument();
		expect(screen.queryByText('Finished work')).not.toBeInTheDocument();
		expect(within(screen.getByRole('region', { name: 'Waiting issues' })).getByText('Deferred work')).toBeInTheDocument();
		await user.selectOptions(screen.getByLabelText('Board status'), 'all');
		expect(within(screen.getByRole('region', { name: 'Closed issues' })).getByText('Finished work')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Open issue issue-6' }));
    expect(screen.getByRole('dialog', { name: 'Issue issue-6' })).toHaveTextContent('Backlog work');
  });

  it('shows the linked planning session on epic detail', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', attempts: [
      { id: 'attempt-0', workId: 'epic-1.plan', phase: 'terminal', session: { platform: 'opencode', id: 'session-0' } },
      { id: 'attempt-1', workId: 'epic-1.plan', phase: 'active', session: { platform: 'opencode', id: 'session-1' } },
    ] } as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([]);
    renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);

    await user.click(await screen.findByRole('tab', { name: 'Plan' }));
    const planning = await screen.findByRole('region', { name: 'Planning' });
    expect(planning).not.toHaveTextContent('attempt-1');
    expect(planning).not.toHaveTextContent('session-1');
    expect(planning).toHaveTextContent('Attempt 2 · Running');
    expect(within(planning).getAllByRole('link', { name: 'Open session' })[0]).toHaveAttribute('href', '/session/session-1?factoryEpic=epic-1');
    expect(planning).toHaveTextContent('1 earlier attempt');
    expect(planning).toHaveTextContent('Attempt 1 · Finished');
  });

  it('shows the latest immutable proposal revision and hash on epic detail', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', proposal: { revision: 2, contentHash: 'sha256:abc123' } } as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([]);
    vi.mocked(api.factoryProposals).mockResolvedValue([{ revision: 1, contentHash: 'sha256:old', manifest: { nodes: [] } }, { revision: 2, contentHash: 'sha256:abc123', manifest: { nodes: [] }, rationaleMarkdown: '# Why' }] as never);
    renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);

    await user.click(await screen.findByRole('tab', { name: 'Plan' }));
    expect(await screen.findByText('Proposal revision: 2')).toBeInTheDocument();
    expect(screen.getByText('Content hash: sha256:abc123')).toBeInTheDocument();
    expect(screen.getByText('Proposal revision: 1')).toBeInTheDocument();
  });

  it('separates board, graph, and plan into tabs with the actions always visible', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' } as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([
      { id: 'epic-1.1', epicId: 'epic-1', kind: 'mol', title: 'Root Mol', status: 'open' },
      { id: 'epic-1.1.1', epicId: 'epic-1', parentId: 'epic-1.1', kind: 'task', title: 'Board work', status: 'open' },
    ] as never);
    vi.mocked(api.factoryProposals).mockResolvedValue([{ revision: 1, contentHash: 'sha256:one', manifest: { nodes: [] } }] as never);
    renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);

    expect(await screen.findByText('Board work')).toBeInTheDocument();
    expect(screen.queryByText('Proposal revision: 1')).not.toBeInTheDocument();
		await user.type(screen.getByLabelText('Find board issues'), 'bowr');
		expect(screen.getByText('Board work')).toBeInTheDocument();
		await user.clear(screen.getByLabelText('Find board issues'));

    await user.click(screen.getByRole('tab', { name: 'Graph' }));
    expect(screen.getByRole('tabpanel', { name: 'Graph' })).toBeInTheDocument();
    expect(screen.getByLabelText('Status legend')).toBeInTheDocument();
    expect(screen.getByTestId('epic-graph')).toBeInTheDocument();
    expect(screen.queryByLabelText('Epic issues by status')).not.toBeInTheDocument();
    // A node opens the same issue details as the board. Dispatched directly:
    // user-event's mousedown reaches d3-zoom, which reads event.view.document
    // and jsdom leaves view null.
    fireEvent.click(screen.getByText('Board work'));
    expect(await screen.findByRole('dialog', { name: 'Issue epic-1.1.1' })).toBeInTheDocument();

    await user.click(screen.getByRole('tab', { name: 'Plan' }));
    expect(await screen.findByText('Proposal revision: 1')).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Plan' })).toHaveAttribute('aria-selected', 'true');

    // Actions never move with the tab.
    expect(within(screen.getByRole('region', { name: 'Epic actions' })).getByRole('button', { name: 'Close epic' })).toBeInTheDocument();
  });

  it('keeps every epic action above the proposal history', async () => {
    vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', planGate: { issueId: 'epic-1.1.2', proposalRevision: 2, proposalHash: 'sha256:abc123', resolution: 'open' } } as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([]);
    vi.mocked(api.factoryProposals).mockResolvedValue([
      { revision: 1, contentHash: 'sha256:old', manifest: { nodes: [{ key: 'old', type: 'implementation', requirement: 'required', title: 'Stale node' }] }, rationaleMarkdown: 'old' },
      { revision: 2, contentHash: 'sha256:abc123', manifest: { nodes: [{ key: 'api', type: 'implementation', requirement: 'required', title: 'Ship API' }, { key: 'ui', type: 'implementation', requirement: 'required', title: 'Ship UI', dependsOn: ['api'] }] }, rationaleMarkdown: 'Because reasons.\n\n[[ocman:card type=factory-epic epic=epic-1 action=approve_plan]]\n\n[Review](/factory/epics/epic-1?human=1)' },
    ] as never);
    renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);

    const actions = await screen.findByRole('region', { name: 'Epic actions' });
    for (const name of ['Approve plan', 'Request revision', 'Reject plan', 'Close epic', 'Pause epic']) {
      expect(within(actions).getByRole('button', { name })).toBeInTheDocument();
    }
    // Creating an epic pours its graph, so there is nothing to pour by hand.
    expect(within(actions).queryByRole('button', { name: 'Pour graph' })).not.toBeInTheDocument();
    // The gate draws exactly the revision it decides on, so the user sees the to-be plan.
    const preview = await within(actions).findByLabelText('Proposed plan');
    expect(within(preview).getByText('Ship API')).toBeInTheDocument();
    expect(within(preview).getByText('Ship UI')).toBeInTheDocument();
    expect(within(preview).queryByText('Stale node')).not.toBeInTheDocument();
    expect(within(preview).getByText('Rationale')).toBeInTheDocument();
    expect(within(preview).getByRole('region', { name: 'Rationale' })).toHaveClass('oc-md');
    expect(within(preview).getByText('Because reasons.')).toBeVisible();
    expect(within(preview).getByText('[[ocman:card type=factory-epic epic=epic-1 action=approve_plan]]')).toBeVisible();
    expect(screen.getAllByRole('link', { name: 'Review' })).toHaveLength(2);
    expect(screen.queryByLabelText('Factory human actions')).not.toBeInTheDocument();
    expect(actions.compareDocumentPosition(screen.getByText('Proposal revision: 2')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it('shows a retryable proposal history error', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' } as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([]);
    vi.mocked(api.factoryProposals).mockRejectedValue(new Error('Proposal history unavailable'));
    renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);

    await user.click(await screen.findByRole('tab', { name: 'Plan' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Proposal history unavailable');
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument();
  });

	it.each([
		['Approve plan', 'Approving…'],
		['Request revision', 'Requesting revision…'],
		['Reject plan', 'Rejecting…'],
	])('shows immediate feedback for %s and permits retry after failure', async (label, pendingLabel) => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', planGate: { issueId: 'epic-1.approval', proposalRevision: 2, proposalHash: 'abc', resolution: 'open' } } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([]);
		let reject!: (error: Error) => void;
		vi.mocked(api.factoryPlanGate).mockReturnValue(new Promise((_, fail) => { reject = fail; }));
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		await user.click(await screen.findByRole('button', { name: label }));
		const pending = await screen.findByRole('button', { name: pendingLabel });
		expect(pending).toBeDisabled();
		expect(pending).toHaveAttribute('aria-busy', 'true');
		for (const name of ['Approve plan', 'Request revision', 'Reject plan'].filter((name) => name !== label)) {
			expect(screen.getByRole('button', { name })).toBeDisabled();
		}
		await user.click(pending);
		expect(api.factoryPlanGate).toHaveBeenCalledTimes(1);
		reject(new Error('Please retry'));
		expect(await screen.findByRole('alert')).toHaveTextContent('Please retry');
		expect(screen.getByRole('button', { name: label })).toBeEnabled();
	});

	it.each([
		['open', 'Pause epic', 'Pausing…'],
		['paused', 'Resume epic', 'Resuming…'],
	])('shows pending feedback while changing an %s epic', async (status, label, pendingLabel) => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status, initialProject: '/repo' } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([]);
		vi.mocked(api.factorySetEpicPaused).mockReturnValue(new Promise(() => {}));
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		await user.click(await screen.findByRole('button', { name: label }));
		expect(await screen.findByRole('button', { name: pendingLabel })).toBeDisabled();
	});

	it('delivers an epic as is after confirmation and reports what was left out', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', progress: { requiredTotal: 3, requiredSucceeded: 2, optionalOpen: 0, deliveryStatus: 'pending' } } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([]);
		vi.mocked(api.factoryDeliverAsIs).mockResolvedValue({ leftOut: ['epic-1.1.3.4'] });
		const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		const button = await screen.findByRole('button', { name: 'Deliver as is' });
		await user.click(button);
		expect(api.factoryDeliverAsIs).not.toHaveBeenCalled();
		await user.click(button);
		expect(api.factoryDeliverAsIs).toHaveBeenCalledWith('epic-1');
		expect(await screen.findByText('Delivering as is. Left out: epic-1.1.3.4.')).toBeInTheDocument();
		confirm.mockRestore();
	});

	it('keeps an open issue drawer in step with live transfer state', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' } as never);
		const open = { id: 'epic-1.3.1', epicId: 'epic-1', project: '/repo', kind: 'task', title: 'Cover gap', status: 'open' };
		vi.mocked(api.factoryIssues).mockResolvedValue([open] as never);
		vi.mocked(api.transferFactoryIssue).mockImplementation(async () => {
			vi.mocked(api.factoryIssues).mockResolvedValue([{ ...open, status: 'deferred', outcomeReason: 'Transferring to the issue tracker' }] as never);
			throw new Error('tracker timed out');
		});
		const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		await user.click(await screen.findByRole('button', { name: 'Open issue epic-1.3.1' }));
		await user.click(await screen.findByRole('button', { name: 'Transfer to issue tracker' }));
		expect(await screen.findByRole('button', { name: 'Cancel transfer' })).toBeInTheDocument();
		expect(screen.queryByRole('button', { name: 'Transfer to issue tracker' })).not.toBeInTheDocument();
		confirm.mockRestore();
	});

	it('reports delivery as is when nothing was left out', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', progress: { requiredTotal: 2, requiredSucceeded: 2, optionalOpen: 0, deliveryStatus: 'pending' } } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([]);
		vi.mocked(api.factoryDeliverAsIs).mockResolvedValue({ leftOut: null } as never);
		const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		await user.click(await screen.findByRole('button', { name: 'Deliver as is' }));
		expect(await screen.findByText('Delivering as is.')).toBeInTheDocument();
		confirm.mockRestore();
	});

	it('offers delivery as is only for pending deliveries with completed work', async () => {
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', progress: { requiredTotal: 3, requiredSucceeded: 3, optionalOpen: 0, deliveryStatus: 'ready_for_review' } } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([]);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		expect(await screen.findByRole('button', { name: 'Pause epic' })).toBeInTheDocument();
		expect(screen.queryByRole('button', { name: 'Deliver as is' })).not.toBeInTheDocument();
	});

	it('keeps closing feedback visible through both container and epic requests', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'mol-1', kind: 'mol', status: 'open' }] as never);
		let finishContainer!: () => void;
		vi.mocked(api.factoryCloseMol).mockReturnValue(new Promise((resolve) => { finishContainer = resolve; }));
		vi.mocked(api.factoryCloseEpic).mockReturnValue(new Promise(() => {}));
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		await user.click(await screen.findByRole('button', { name: 'Close epic' }));
		expect(await screen.findByRole('button', { name: 'Closing…' })).toBeDisabled();
		expect(api.factoryCloseEpic).not.toHaveBeenCalled();
		finishContainer();
		await waitFor(() => expect(api.factoryCloseEpic).toHaveBeenCalled());
		expect(screen.getByRole('button', { name: 'Closing…' })).toHaveAttribute('aria-busy', 'true');
	});

	it('offers a confirmed stop even before there is any completed work', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryDeliverAsIs).mockClear();
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Stuck before planning', status: 'open', initialProject: '/repo' } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([]);
		vi.mocked(api.factoryCloseEpic).mockResolvedValue(undefined);
		const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		const stop = await screen.findByRole('button', { name: 'Stop epic' });
		await user.click(stop);
		expect(api.factoryCloseEpic).not.toHaveBeenCalled();
		await user.click(stop);
		await waitFor(() => expect(api.factoryCloseEpic).toHaveBeenCalledWith('epic-1', true));
		expect(confirm).toHaveBeenCalledWith(expect.stringContaining('unfinished work is cancelled'));
		expect(api.factoryDeliverAsIs).not.toHaveBeenCalled();
		confirm.mockRestore();
	});

	it('keeps only current Epic decisions in the action inbox', async () => {
		vi.mocked(api.factoryEpics).mockResolvedValue([
			{ id: 'retired', goal: 'Stopped loop', status: 'closed', initialProject: '/repo', progress: { stuck: true }, planGate: { issueId: 'retired-plan', resolution: 'open', proposalRevision: 1 } },
			{ id: 'epic-1', goal: 'Current work', status: 'open', initialProject: '/repo' },
		] as never);
		vi.mocked(api.factoryIssues).mockImplementation(async (id) => (id === 'retired' ? [
			{ id: 'old', epicId: id, kind: 'gate', title: 'Obsolete recovery', status: 'open', recovery: { issueId: 'old', epicId: id, resolution: 'open', question: 'Repeat the loop?', choices: [] } },
		] : [
			{ id: 'cancelled', epicId: id, kind: 'gate', title: 'Cancelled recovery', status: 'closed', recovery: { issueId: 'cancelled', epicId: id, resolution: 'open', question: 'Already cancelled', choices: [] } },
			{ id: 'current', epicId: id, kind: 'gate', title: 'Current permission', status: 'open', authority: { issueId: 'current', epicId: id, resolution: 'open', permission: 'bash', target: 'git push' } },
		]) as never);
		renderFactory(<MemoryRouter><FactoryOverview /></MemoryRouter>);
		expect(await screen.findByText('Current permission')).toBeInTheDocument();
		expect(screen.queryAllByRole('button', { name: 'Resume' })).toHaveLength(0);
		expect(screen.queryByRole('link', { name: 'Review plan' })).not.toBeInTheDocument();
		expect(screen.getByText('1 action')).toBeInTheDocument();
	});

	it.each([
		['Validate Formula', 'Validating…', 'validateFactoryFormula'],
		['Preview Formula', 'Previewing…', 'previewFactoryFormula'],
		['Save immutable revision', 'Saving…', 'saveFactoryFormula'],
	] as const)('shows progress for %s and disables competing formula actions', async (label, pendingLabel, method) => {
		const user = userEvent.setup();
		vi.mocked(api[method]).mockReturnValue(new Promise(() => {}));
		renderFactory(<MemoryRouter><FactoryConfiguration /></MemoryRouter>);
		await user.type(await screen.findByLabelText('Custom Formula ID'), 'custom/example');
		await user.click(screen.getByRole('button', { name: label }));
		const pending = await screen.findByRole('button', { name: pendingLabel });
		expect(pending).toHaveAttribute('aria-busy', 'true');
		expect(pending).toBeDisabled();
		for (const name of ['Validate Formula', 'Preview Formula', 'Save immutable revision'].filter((name) => name !== label)) {
			expect(screen.getByRole('button', { name })).toBeDisabled();
		}
	});

	it('approves the exact unresolved Plan gate revision', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic)
			.mockResolvedValueOnce({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', planGate: { issueId: 'epic-1.approval', proposalRevision: 2, proposalHash: 'abc', resolution: 'open' } } as never)
			.mockResolvedValueOnce({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', planGate: { issueId: 'epic-1.approval', proposalRevision: 2, proposalHash: 'abc', resolution: 'approved' } } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([]);
		vi.mocked(api.factoryProposals).mockResolvedValue([]);
		vi.mocked(api.factoryPlanGate).mockResolvedValue({ resolution: 'approved' } as never);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		await user.click(await screen.findByRole('button', { name: 'Approve plan' }));
		await waitFor(() => expect(api.factoryPlanGate).toHaveBeenCalledWith('epic-1', 'approve', { expectedRevision: 2, expectedHash: 'abc', feedback: '' }));
		expect(await screen.findByText("Plan approved. We're starting work.")).toBeInTheDocument();
	});

	it('checks for a new proposal after requesting a revision', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic)
			.mockResolvedValueOnce({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', planGate: { issueId: 'epic-1.approval', proposalRevision: 2, proposalHash: 'abc', resolution: 'revision_requested' } } as never)
			.mockResolvedValueOnce({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', planGate: { issueId: 'epic-1.approval', proposalRevision: 3, proposalHash: 'def', resolution: 'open' } } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([]);
		vi.mocked(api.factoryProposals).mockResolvedValueOnce([]).mockResolvedValueOnce([{ revision: 3, contentHash: 'def', manifest: { nodes: [] } }] as never);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		expect(await screen.findByText('Revision requested. Waiting for a new Plan proposal.')).toHaveAttribute('role', 'status');
		expect(screen.queryByRole('button', { name: 'Approve plan' })).not.toBeInTheDocument();
		await user.click(screen.getByRole('button', { name: 'Check for new proposal' }));
		expect(await screen.findByRole('button', { name: 'Approve plan' })).toBeInTheDocument();
		expect(await screen.findByText('Proposal revision: 3')).toBeInTheDocument();
	});

	it('announces a rejected Plan without malformed feedback', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic)
			.mockResolvedValueOnce({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', planGate: { issueId: 'epic-1.approval', proposalRevision: 2, proposalHash: 'abc', resolution: 'open' } } as never)
			.mockResolvedValueOnce({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', planGate: { issueId: 'epic-1.approval', proposalRevision: 2, proposalHash: 'abc', resolution: 'rejected' } } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([]);
		vi.mocked(api.factoryProposals).mockResolvedValue([]);
		vi.mocked(api.factoryPlanGate).mockResolvedValue({ resolution: 'rejected' } as never);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		await user.click(await screen.findByRole('button', { name: 'Reject plan' }));
		expect(await screen.findByRole('status')).toHaveTextContent('Plan rejected.');
	});

	it('distinguishes optional work from closure blockers and closes the root Mol as part of closing the Epic', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo', progress: { requiredTotal: 3, requiredSucceeded: 2, optionalOpen: 4, closureBlockers: ['Required review'] } } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'epic-1.1', epicId: 'epic-1', kind: 'mol', title: 'Root Mol', status: 'open' }] as never);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		expect(await screen.findByText('Required work: 2/3 complete. Optional work open: 4.')).toBeInTheDocument();
		expect(screen.getByText('Closure blocked by: Required review')).toBeInTheDocument();
		expect(screen.queryByRole('button', { name: 'Close Mol' })).not.toBeInTheDocument();
		vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true);
		vi.mocked(api.factoryCloseEpic).mockRejectedValueOnce(Object.assign(new Error('factory Epic closure is blocked'), { status: 409 }));
		await user.click(screen.getByRole('button', { name: 'Close epic' }));
		await waitFor(() => expect(api.factoryCloseMol).toHaveBeenCalledWith('epic-1', 'epic-1.1'));
		await waitFor(() => expect(api.factoryCloseEpic).toHaveBeenCalledWith('epic-1', false));
		expect(api.factoryCloseEpic).toHaveBeenCalledTimes(1);
		vi.mocked(api.factoryCloseEpic).mockRejectedValueOnce(Object.assign(new Error('factory Epic closure is blocked'), { status: 409 }));
		await user.click(screen.getByRole('button', { name: 'Close epic' }));
		await waitFor(() => expect(api.factoryCloseEpic).toHaveBeenLastCalledWith('epic-1', true));
		expect(window.confirm).toHaveBeenCalledWith('Stop this epic without delivery? All workers stop, unfinished work is cancelled, and partial files and history are preserved.');
	});

	it('finishes Epic closure while the dependency catalog refetch is pending', async () => {
		const user = userEvent.setup();
		const epic = { id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' } as const;
		vi.mocked(api.factoryEpic).mockResolvedValue(epic as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'root', epicId: 'epic-1', kind: 'mol', title: 'Root Mol', status: 'open', project: '/repo' }]);
		const pendingRefresh = vi.fn(() => new Promise<never>(() => {}));
		vi.mocked(api.factoryGraphTargets).mockResolvedValueOnce([]).mockImplementation(pendingRefresh);
		vi.mocked(api.factoryCloseEpic).mockImplementation(async () => {
			expect(api.factoryCloseMol).toHaveBeenCalledWith('epic-1', 'root');
			expect(pendingRefresh).toHaveBeenCalled();
			vi.mocked(api.factoryEpic).mockResolvedValue({ ...epic, status: 'closed' } as never);
		});
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		await waitFor(() => expect(screen.getByRole('button', { name: 'Manage graph' })).toBeEnabled());
		await user.click(screen.getByRole('button', { name: 'Close epic' }));
		await waitFor(() => expect(api.factoryCloseEpic).toHaveBeenCalledWith('epic-1', false));
		await waitFor(() => expect(screen.getByTestId('epic-status')).toHaveTextContent('closed'));
		expect(await screen.findByRole('button', { name: 'Close epic' })).toBeEnabled();
	});

	it('shows progressive delivery status for each changed project', async () => {
		vi.mocked(api.factoryEpic).mockResolvedValue({
			id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo',
			progress: {
				requiredTotal: 4, requiredSucceeded: 3, optionalOpen: 0, deliveryStatus: 'pending',
				projectDeliveries: [
					{ project: '/repo', issueId: 'delivery-1', status: 'ready_for_review', lineage: 1 },
					{ project: '/repo', issueId: 'delivery-3', status: 'ready', lineage: 2 },
					{ project: '/other', issueId: 'delivery-2', status: 'waiting', lineage: 1 },
				],
			},
		} as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([]);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		const deliveries = await screen.findByRole('list', { name: 'Project deliveries' });
		expect(within(deliveries).getAllByText('/repo')).toHaveLength(2);
		expect(within(deliveries).getByText('Ready for review')).toBeInTheDocument();
		expect(within(deliveries).getByText('Delivery 2')).toBeInTheDocument();
		expect(within(deliveries).getByText('Ready')).toBeInTheDocument();
		expect(within(deliveries).getByText('/other')).toBeInTheDocument();
		expect(within(deliveries).getByText('Waiting')).toBeInTheDocument();
	});

	it('reports the Epic closure guard rather than the hidden root Mol failure', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'epic-1.1', epicId: 'epic-1', kind: 'mol', title: 'Root Mol', status: 'open' }] as never);
		vi.mocked(api.factoryCloseMol).mockRejectedValue(new Error('factory Mol has incomplete required work'));
		vi.mocked(api.factoryCloseEpic).mockRejectedValueOnce(Object.assign(new Error('close the root Mol successfully before closing the Epic'), { status: 409 }));
		vi.spyOn(window, 'confirm').mockReturnValue(false);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		await user.click(await screen.findByRole('button', { name: 'Close epic' }));
		await waitFor(() => expect(api.factoryCloseEpic).toHaveBeenCalledWith('epic-1', false));
		expect(await screen.findByRole('alert')).toHaveTextContent('close the root Mol successfully before closing the Epic');
		expect(screen.queryByText('factory Mol has incomplete required work')).not.toBeInTheDocument();
	});

	it('pauses and resumes an epic', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic)
			.mockResolvedValueOnce({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' } as never)
			.mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'paused', initialProject: '/repo' } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([]);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);
		await user.click(await screen.findByRole('button', { name: 'Pause epic' }));
		await waitFor(() => expect(api.factorySetEpicPaused).toHaveBeenCalledWith('epic-1', true));
		await user.click(await screen.findByRole('button', { name: 'Resume epic' }));
		await waitFor(() => expect(api.factorySetEpicPaused).toHaveBeenCalledWith('epic-1', false));
	});

	it('explains delayed, retry, blocked, and conditional queue dispatch states', async () => {
		vi.mocked(api.factoryQueue).mockResolvedValue([
			{ id: 'implement-1', epicId: 'epic-1', title: 'Active implementation', project: '/other', state: 'running', attemptId: 'attempt-1', session: { platform: 'opencode', id: 'session-1' } },
			{ id: 'implement-2', epicId: 'epic-2', title: 'Next implementation', project: '/repo', state: 'ready' },
			{ id: 'implement-3', epicId: 'epic-3', title: 'Waiting implementation', project: '/repo', state: 'terminally_blocked', blockers: [{ id: 'gate-1', reason: 'Rejected', outcome: 'failed' }] },
			{ id: 'implement-4', epicId: 'epic-4', title: 'Retry implementation', project: '/repo', state: 'retry_wait', retryAt: 1_700_000_000_000, retryAttempts: 2 },
			{ id: 'implement-5', epicId: 'epic-5', title: 'Skipped recovery', project: '/repo', state: 'not_applicable', blockers: [{ id: 'test-1', reason: 'Passed', outcome: 'succeeded' }] },
			{ id: 'implement-6', epicId: 'epic-6', title: 'Undelivered optional work', project: '/repo', state: 'not_applicable', outcomeReason: 'Final delivery is complete; this work will not run.' },
			{ id: 'implement-deferred', epicId: 'epic-6', title: 'Deferred implementation', project: '/repo', state: 'deferred', outcomeReason: 'waiting for review' },
			{ id: 'implement-7', epicId: 'epic-7', title: 'Merge-gated implementation', project: '/app', state: 'waiting', blockers: [{ id: 'delivery-1', type: 'merge_gated', reason: 'Waiting for the Project Delivery PR to merge.', outcome: 'open' }] },
			{ id: 'implement-8', epicId: 'epic-8', title: 'Unknown blocker', project: '/repo', state: 'terminally_blocked' },
			{ id: 'implement-9', epicId: 'epic-9', title: 'Conditional work', project: '/repo', state: 'not_applicable' },
			{ id: 'implement-10', epicId: 'epic-10', title: 'Unexplained delay', project: '/repo', state: 'deferred' },
			{ id: 'implement-11', epicId: 'epic-11', title: 'Unscheduled retry', project: '/repo', state: 'retry_wait' },
			{ id: 'implement-12', epicId: 'epic-12', title: 'Plain wait', project: '/repo', state: 'waiting' },
			{ id: 'implement-13', epicId: 'epic-13', title: 'Reference work', project: '/repo', state: 'reference' },
			{ id: 'implement-14', epicId: 'epic-14', title: 'Paused work', project: '/repo', state: 'paused' },
		] as never);
    renderFactory(<MemoryRouter><FactoryQueue /></MemoryRouter>);

		const active = await screen.findByRole('region', { name: 'Active work items' });
		expect(within(active).getByTitle('/other')).toHaveTextContent('other');
		expect(within(active).getByTestId('cell-project')).toHaveAttribute('href', '/project/%2Fother');
		expect(within(active).getByTestId('cell-epic')).toHaveAttribute('href', '/factory/epics/epic-1');
    expect(screen.getByRole('link', { name: 'Open session session-1' })).toHaveAttribute('href', '/session/session-1');
		expect(screen.getByRole('region', { name: 'Next up items' })).toBeInTheDocument();
		expect(screen.getByRole('region', { name: 'Waiting work items' })).toBeInTheDocument();
		expect(screen.getByText('Next implementation')).toBeInTheDocument();
		expect(screen.getByText('Waiting implementation')).toBeInTheDocument();
		expect(screen.getByText('Retry implementation')).toBeInTheDocument();
		expect(screen.getByText('Waiting implementation').closest('[role="listitem"]')).toHaveTextContent('Dispatch: cannot proceed because gate-1 failed: Rejected.');
		expect(screen.getByText('Dispatch: retry 2 scheduled for 2023-11-14T22:13:20.000Z.')).toBeInTheDocument();
		expect(screen.getByText('Skipped recovery').closest('[role="listitem"]')).toHaveTextContent('Dispatch: not applicable because the recovery condition was not met (test-1 succeeded: Passed).');
		expect(screen.getByText('Undelivered optional work').closest('[role="listitem"]')).toHaveTextContent('Dispatch: Final delivery is complete; this work will not run.');
		expect(screen.getByText('Dispatch: delayed: waiting for review.')).toBeInTheDocument();
		expect(screen.getByText('Merge-gated implementation').closest('[role="listitem"]')).toHaveTextContent('merge gate on delivery-1 open: Waiting for the Project Delivery PR to merge.');
		expect(screen.getByText('Unknown blocker').closest('[role="listitem"]')).toHaveTextContent('Dispatch: cannot proceed because a prerequisite failed.');
		expect(screen.getByText('Conditional work').closest('[role="listitem"]')).toHaveTextContent('Dispatch: not applicable because the recovery condition was not met.');
		expect(screen.getByText('Unexplained delay').closest('[role="listitem"]')).toHaveTextContent('Dispatch: delayed.');
		expect(screen.getByText('Unscheduled retry').closest('[role="listitem"]')).toHaveTextContent('Dispatch: retry 0 scheduled for a later time.');
		expect(screen.getByText('Plain wait').closest('[role="listitem"]')).toHaveTextContent('Dispatch: waiting for prerequisites.');
		expect(screen.getByText('Reference work').closest('[role="listitem"]')).toHaveTextContent('Dispatch: reference work is not scheduled.');
		expect(screen.getByText('Paused work').closest('[role="listitem"]')).toHaveTextContent('Dispatch: epic paused.');
		expect(screen.getByText('Capacity: 10 global, 4 per project.')).toBeInTheDocument();
		expect(screen.getByText('/other')).toBeInTheDocument();
	});

	it('links cross-Epic blocker evidence without treating it as local progress', async () => {
		vi.mocked(api.factoryQueue).mockResolvedValue([{ id: 'implement-1', epicId: 'epic-1', title: 'Waiting implementation', project: '/repo', state: 'terminally_blocked', blockers: [{ id: 'review-1', epicId: 'epic-2', reason: 'Rejected', outcome: 'failed' }] }] as never);
		renderFactory(<MemoryRouter><FactoryQueue /></MemoryRouter>);

		const blocker = await screen.findByRole('link', { name: 'Open blocker review-1' });
		expect(blocker).toHaveAttribute('href', '/factory/issues/review-1');
		expect(blocker.parentElement?.parentElement).toHaveTextContent('Dispatch: cannot proceed because review-1 in Work Epic epic-2 failed: Rejected.');
	});

	it('shows a failed issue outcome in its drawer', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'issue-1', epicId: 'epic-1', kind: 'implementation', title: 'Apply change', status: 'closed', outcome: 'failed', outcomeReason: 'Tests failed', dispatchState: 'completed' }] as never);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);

		expect(screen.queryByRole('button', { name: 'Open issue issue-1' })).not.toBeInTheDocument();
		await user.selectOptions(await screen.findByLabelText('Board status'), 'all');
		await user.click(await screen.findByRole('button', { name: 'Open issue issue-1' }));
		expect(screen.getByRole('dialog', { name: 'Issue issue-1' })).toHaveTextContent('failed: Tests failed');
	});

  it('creates graph work from keyboard-entered fields and refreshes the graph', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpics).mockResolvedValue([
      { id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' },
      { id: 'epic-2', goal: 'Review Factory', status: 'open', initialProject: '/review' },
    ] as never);
    vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' } as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'epic-1.1', epicId: 'epic-1', project: '/app', kind: 'task', title: 'Plan', status: 'open', dependsOn: [{ id: 'epic-2.2', type: 'merge_gated' }] }]);
    vi.mocked(api.factoryGraphTargets).mockResolvedValue([
      { id: 'epic-2.1', epicId: 'epic-2', project: '/sdk', kind: 'task', title: 'Review', status: 'open' },
      { id: 'epic-2.2', epicId: 'epic-2', project: '/sdk', kind: 'delivery', title: 'SDK delivery 1', status: 'closed', createdAt: 1 },
      { id: 'epic-2.3', epicId: 'epic-2', project: '/sdk', kind: 'delivery', title: 'SDK delivery 2', status: 'open', createdAt: 2 },
    ]);
    renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);

    const manage = await screen.findByRole('button', { name: 'Manage graph' });
    expect(screen.queryByLabelText('Graph action')).not.toBeInTheDocument();
    await user.click(manage);
    await user.selectOptions(screen.getByLabelText('Graph action'), 'edit');
    expect(screen.getByLabelText('Work title')).toHaveValue('Plan');
    await user.selectOptions(screen.getByLabelText('Graph action'), 'link');
    expect(screen.getByRole('option', { name: 'Work Epic epic-2: Review (epic-2.1)' })).toBeInTheDocument();
		expect(screen.getByRole('option', { name: 'Merge gated' })).toBeInTheDocument();
		await user.selectOptions(screen.getByLabelText('Dependency type'), 'merge_gated');
		expect(screen.getByRole('option', { name: 'Work Epic epic-2: SDK delivery 1 (epic-2.2)' })).toBeInTheDocument();
		expect(screen.getByLabelText('Dependency target')).toHaveValue('epic-2.3');
		expect(screen.queryByRole('option', { name: 'Work Epic epic-2: Review (epic-2.1)' })).not.toBeInTheDocument();
		await user.selectOptions(screen.getByLabelText('Graph action'), 'unlink');
		expect(screen.getByLabelText('Dependency target')).toHaveValue('epic-2.2');
    await user.selectOptions(screen.getByLabelText('Graph action'), 'create');
    await user.type(screen.getByLabelText('Work title'), 'Implement controls');
    await user.type(screen.getByLabelText('Work description'), 'Keyboard accessible');
    await user.tab();
    expect(screen.getByLabelText('Requirement')).toHaveFocus();
    await user.click(screen.getByRole('button', { name: 'Save graph change' }));

    await waitFor(() => expect(api.mutateFactoryGraph).toHaveBeenCalledWith('epic-1', {
      action: 'create', issueId: 'epic-1.1', parentId: 'epic-1.1', kind: 'task', title: 'Implement controls', description: 'Keyboard accessible', requirement: 'required',
    }));
    await waitFor(() => expect(api.factoryGraphTargets).toHaveBeenCalledTimes(2));
    expect(api.factoryEpics).not.toHaveBeenCalled();
    expect(vi.mocked(api.factoryIssues).mock.calls.map(([id]) => id)).toEqual(['epic-1', 'epic-1']);
  });

  it('lets graph edits work when the dependency catalog fails, and retries the picker', async () => {
    const user = userEvent.setup();
    const local = { id: 'local', epicId: 'epic-1', project: '/repo', kind: 'task', title: 'Local work', status: 'open' };
    const target = { ...local, id: 'remote', epicId: 'epic-2', title: 'Other work' };
    vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' } as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([local]);
    vi.mocked(api.factoryGraphTargets).mockRejectedValueOnce(new Error('Targets unavailable')).mockResolvedValueOnce([target]);
    renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);

    await user.click(await screen.findByRole('button', { name: 'Manage graph' }));
    const dialog = within(screen.getByRole('dialog', { name: 'Manage graph' }));
    expect(dialog.getByRole('button', { name: 'Save graph change' })).toBeEnabled();
    await user.selectOptions(dialog.getByLabelText('Graph action'), 'link');
    expect(dialog.getByRole('alert')).toHaveTextContent('Targets unavailable');
    expect(dialog.getByRole('button', { name: 'Save graph change' })).toBeDisabled();
    await user.click(dialog.getByRole('button', { name: 'Retry' }));
    expect(await dialog.findByRole('option', { name: 'Work Epic epic-2: Other work (remote)' })).toBeInTheDocument();
    expect(dialog.getByRole('button', { name: 'Save graph change' })).toBeEnabled();
  });

	it('prevents unconfirmed deletion and announces graph mutation errors', async () => {
    const user = userEvent.setup();
    vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' } as never);
    vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'epic-1.1', epicId: 'epic-1', kind: 'task', title: 'Open work', status: 'open' }] as never);
    vi.mocked(api.factoryProposals).mockResolvedValue([]);
    vi.mocked(api.mutateFactoryGraph).mockRejectedValue(new Error('factory dependency creates a cycle'));
    renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);

    await user.click(await screen.findByRole('button', { name: 'Manage graph' }));

    await screen.findByRole('heading', { name: 'Manage graph' });
    await user.selectOptions(screen.getByLabelText('Graph action'), 'delete');
    expect(screen.getByRole('button', { name: 'Soft-delete work' })).toBeDisabled();
    await user.click(screen.getByRole('checkbox'));
    await user.click(screen.getByRole('button', { name: 'Soft-delete work' }));

    expect(await screen.findByRole('alert')).toHaveTextContent('factory dependency creates a cycle');
  });

  it('shows queue loading state', async () => {
    const pending = new Promise<never>(() => {});
    vi.mocked(api.factoryQueue).mockReturnValueOnce(pending);
    renderFactory(<MemoryRouter><FactoryQueue /></MemoryRouter>);
    expect(await screen.findByRole('status')).toHaveTextContent('Loading execution queue…');
  });

  it('shows queue empty state', async () => {
    vi.mocked(api.factoryQueue).mockResolvedValue([]);
    renderFactory(<MemoryRouter><FactoryQueue /></MemoryRouter>);
    expect(await screen.findByText('No implementation work is active or waiting.')).toBeInTheDocument();
  });

	it('shows queue empty state when only completed history is returned', async () => {
		vi.mocked(api.factoryQueue).mockResolvedValue([{ id: 'implement-1', epicId: 'epic-1', title: 'Completed implementation', project: '/repo', state: 'completed' }] as never);
		renderFactory(<MemoryRouter><FactoryQueue /></MemoryRouter>);
		expect(await screen.findByText('No implementation work is active or waiting.')).toBeInTheDocument();
	});

	it('keeps deletion audit context after a graph mutation', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryEpic).mockResolvedValue({ id: 'epic-1', goal: 'Ship Factory', status: 'open', initialProject: '/repo' } as never);
		vi.mocked(api.factoryIssues).mockResolvedValue([{ id: 'epic-1.1', epicId: 'epic-1', kind: 'task', title: 'Open work', status: 'open' }, { id: 'epic-1.2', epicId: 'epic-1', kind: 'task', title: 'Delayed work', status: 'deferred', dispatchState: 'deferred', outcomeReason: 'waiting for review' }] as never);
		vi.mocked(api.factoryRemovedIssues).mockResolvedValue([{ id: 'epic-1.0', epicId: 'epic-1', kind: 'task', title: 'Removed work', status: 'open', removedAt: 1_700_000_000_000 }] as never);
		vi.mocked(api.factoryProposals).mockResolvedValue([]);
		renderFactory(<MemoryRouter initialEntries={['/factory/epics/epic-1']}><Routes><Route path="/factory/epics/:id" element={<FactoryEpicDetail />} /></Routes></MemoryRouter>);

		expect(await screen.findByRole('button', { name: 'Open issue epic-1.2' })).toBeInTheDocument();
		await user.click(screen.getByRole('button', { name: 'Manage graph' }));
		await user.selectOptions(screen.getByLabelText('Graph action'), 'delete');
		await user.click(screen.getByRole('checkbox'));
		await user.click(screen.getByRole('button', { name: 'Soft-delete work' }));

		expect(await screen.findByRole('status')).toHaveTextContent('Work soft-deleted. It remains in Factory audit history.');
		expect(screen.getByRole('region', { name: 'Removed work audit' })).toHaveTextContent('Removed work');
	});

  it('shows queue errors', async () => {
    vi.mocked(api.factoryQueue).mockRejectedValue(new Error('Queue unavailable'));
    renderFactory(<MemoryRouter><FactoryQueue /></MemoryRouter>);
    expect(await screen.findByRole('alert')).toHaveTextContent('Queue unavailable');
  });

	it('shows capacity errors without hiding queue state', async () => {
		vi.mocked(api.factoryQueue).mockResolvedValue([]);
		vi.mocked(api.factoryCapacityPolicy).mockRejectedValue(new Error('Capacity unavailable'));
		renderFactory(<MemoryRouter><FactoryQueue /></MemoryRouter>);
		expect(await screen.findByRole('alert')).toHaveTextContent('Capacity unavailable');
		expect(screen.getByText('No implementation work is active or waiting.')).toBeInTheDocument();
	});

	it('shows the immutable tracer Formula with its validation state', async () => {
		renderFactory(<MemoryRouter><FactoryConfiguration /></MemoryRouter>);

		expect(await screen.findByRole('heading', { name: 'Factory configuration' })).toBeInTheDocument();
		expect(await screen.findByLabelText('Tracer Formula source')).toHaveValue(workflowSource);
		expect(screen.getByRole('status')).toHaveTextContent('Formula is valid');
		expect(within(screen.getByTestId('epic-graph')).getByText('plan')).toBeInTheDocument();
		expect(within(screen.getByTestId('epic-graph')).getByRole('button', { name: 'Fit view' })).toBeInTheDocument();
	});

	it('shows Factory configuration query and validation errors', async () => {
		const user = userEvent.setup();
		vi.mocked(api.factoryCapacityPolicy).mockRejectedValue(new Error('Capacity unavailable'));
		vi.mocked(api.factoryFormula).mockRejectedValue(new Error('Formula unavailable'));
		vi.mocked(api.factoryFormulas).mockRejectedValue(new Error('Revisions unavailable'));
		vi.mocked(api.validateFactoryFormula).mockRejectedValue(new Error('Invalid YAML'));
		renderFactory(<MemoryRouter><FactoryConfiguration /></MemoryRouter>);
		expect(await screen.findByText('Capacity unavailable')).toBeInTheDocument();
		expect(await screen.findByText('Formula unavailable')).toBeInTheDocument();
		expect(await screen.findByText('Revisions unavailable')).toBeInTheDocument();
		await user.type(screen.getByLabelText('Custom Formula ID'), 'custom/team');
		fireEvent.change(screen.getByLabelText('Formula YAML'), { target: { value: 'invalid: true' } });
		await user.click(screen.getByRole('button', { name: 'Validate Formula' }));
		expect(await screen.findByText('Invalid YAML')).toBeInTheDocument();
	});

	it('offers accessible YAML Formula controls', () => {
		renderFactory(<MemoryRouter><FactoryConfiguration /></MemoryRouter>);

		expect(screen.getByLabelText('Custom Formula ID')).toBeInTheDocument();
		expect(screen.getByLabelText('Formula YAML')).toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Validate Formula' })).toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Preview Formula' })).toBeInTheDocument();
		expect(screen.getByRole('button', { name: 'Save immutable revision' })).toBeInTheDocument();
	});

	it('saves global and per-project capacity policy', async () => {
		const user = userEvent.setup();
		vi.mocked(api.setFactoryCapacityPolicy).mockResolvedValue({ globalCapacity: 12, projectCapacity: 3, projectOverrides: { '/repo': 2 } });
		renderFactory(<MemoryRouter><FactoryConfiguration /></MemoryRouter>);
		const global = await screen.findByLabelText('Global implementation capacity');
		await user.clear(global);
		await user.type(global, '12');
		await user.click(screen.getByRole('button', { name: 'Save capacity policy' }));
		await waitFor(() => expect(api.setFactoryCapacityPolicy).toHaveBeenCalledWith({ globalCapacity: 12, projectCapacity: 4, projectOverrides: { '/repo': 2 } }));
	});

	it('announces rejected capacity updates', async () => {
		const user = userEvent.setup();
		vi.mocked(api.setFactoryCapacityPolicy).mockRejectedValue(new Error('factory capacity must be between 1 and 1000'));
		renderFactory(<MemoryRouter><FactoryConfiguration /></MemoryRouter>);
		await screen.findByLabelText('Project capacity overrides (JSON)');
		await user.click(screen.getByRole('button', { name: 'Save capacity policy' }));
		expect(await screen.findByRole('alert')).toHaveTextContent('factory capacity must be between 1 and 1000');
	});

	it('draws built-in, stored, and preview Formula graphs', async () => {
		const user = userEvent.setup();
		const formula = { id: 'custom/team', version: 1, name: 'Team', source: 'version = 1\nname = "Team"\n', hash: 'hash', sourceHash: 'source', inputs: [], nodes: [{ key: 'plan', kind: 'plan' }, { key: 'approval', kind: 'gate' }], edges: [{ from: 'approval', to: 'plan' }], compiled: { name: 'Team' }, valid: true };
		vi.mocked(api.factoryFormula).mockResolvedValue(formula);
		vi.mocked(api.factoryFormulas).mockResolvedValue([formula]);
		vi.mocked(api.previewFactoryFormula).mockResolvedValue(formula);
		renderFactory(<MemoryRouter><FactoryConfiguration /></MemoryRouter>);
		expect(await screen.findByTestId('epic-graph')).toBeInTheDocument();
		await user.selectOptions(screen.getByLabelText('Formula'), 'custom/team@1');
		expect(within(screen.getByRole('region', { name: 'Formula inspection' })).getByTestId('epic-graph')).toBeInTheDocument();
		await user.clear(screen.getByLabelText('Custom Formula ID'));
		await user.type(screen.getByLabelText('Custom Formula ID'), 'custom/team');
		await user.click(screen.getByRole('button', { name: 'Preview Formula' }));
		expect(within(await screen.findByRole('region', { name: 'Formula preview' })).getByTestId('epic-graph')).toBeInTheDocument();
	});

	it('loads a revision for prompt editing and can customize the built-in defaults', async () => {
		const user = userEvent.setup();
		const base = { id: 'ocman/tracer', version: 3, name: 'Tracer', source: workflowSource, hash: 'hash', sourceHash: 'source', inputs: [], nodes: [], edges: [], valid: true };
		vi.mocked(api.factoryFormula).mockResolvedValue(base);
		vi.mocked(api.factoryFormulas).mockResolvedValue([{ ...base, id: 'custom/team', version: 2, source: workflowSource.replace('name: Tracer', 'name: Team') }]);
		renderFactory(<MemoryRouter><FactoryConfiguration /></MemoryRouter>);
		const customize = await screen.findByRole('button', { name: 'Customize Tracer' });
		expect(screen.getByLabelText('Formula YAML')).toHaveValue(workflowSource);
		await user.click(customize);
		expect(screen.getByLabelText('Custom Formula ID')).toHaveValue('custom/tracer');
		expect(screen.getByLabelText('Formula YAML')).toHaveValue(workflowSource);
		await user.selectOptions(screen.getByLabelText('Formula'), 'custom/team@2');
		expect(screen.getByLabelText('Custom Formula ID')).toHaveValue('custom/team');
		expect(screen.getByLabelText('Formula YAML')).toHaveValue(workflowSource.replace('name: Tracer', 'name: Team'));
		await user.selectOptions(screen.getByLabelText('Formula'), 'new');
		expect(screen.getByLabelText('Custom Formula ID')).toHaveValue('');
		expect(screen.getByLabelText('Formula YAML')).toHaveValue(workflowSource);
	});

	it('edits stage prompts in a new revision with a collapsed source editor', async () => {
		const user = userEvent.setup();
		vi.mocked(api.saveFactoryFormula).mockResolvedValue({ id: 'custom/team', version: 2, valid: true } as never);
		renderFactory(<MemoryRouter><FactoryConfiguration /></MemoryRouter>);
		await user.type(screen.getByLabelText('Custom Formula ID'), 'custom/team');
		const source = screen.getByLabelText('Formula YAML');
		expect(source).toHaveAttribute('rows', '15');
		expect(source.closest('details')).not.toHaveAttribute('open');
		await user.click(screen.getByText('Formula source', { selector: 'summary' }));
		expect(source).toBeVisible();
		const edited = workflowSource.replace('Implement the assigned task', 'Test first, then implement the assigned task');
		fireEvent.change(source, { target: { value: edited } });
		await user.click(screen.getByRole('button', { name: 'Save immutable revision' }));
		await waitFor(() => expect(api.saveFactoryFormula).toHaveBeenCalledWith(expect.objectContaining({ id: 'custom/team', source: edited }), expect.anything()));
	});

	it('announces preview and save success', async () => {
		const user = userEvent.setup();
		vi.mocked(api.previewFactoryFormula).mockResolvedValue({ hash: 'preview-hash', sourceHash: 'preview-source-hash', compiled: {}, valid: true } as never);
		vi.mocked(api.saveFactoryFormula).mockResolvedValue({ id: 'custom/team', version: 1, hash: 'saved-hash', sourceHash: 'saved-source-hash', compiled: {}, valid: true } as never);
		renderFactory(<MemoryRouter><FactoryConfiguration /></MemoryRouter>);
		await user.type(screen.getByLabelText('Custom Formula ID'), 'custom/team');
		await user.click(screen.getByRole('button', { name: 'Preview Formula' }));
		expect(await screen.findByText('Preview valid: preview-hash')).toHaveAttribute('role', 'status');
		await user.click(screen.getByRole('button', { name: 'Save immutable revision' }));
		expect(await screen.findByText('Formula saved: custom/team@1')).toHaveAttribute('role', 'status');
	});

	it('shows every Formula validation diagnostic', async () => {
		const user = userEvent.setup();
		vi.mocked(api.previewFactoryFormula).mockResolvedValue({ valid: false, errors: ['composition child is missing binding for goal', 'composition child binding initial_project is unresolved'] } as never);
		renderFactory(<MemoryRouter><FactoryConfiguration /></MemoryRouter>);
		await user.type(screen.getByLabelText('Custom Formula ID'), 'custom/team');

		await user.click(screen.getByRole('button', { name: 'Preview Formula' }));
		expect(api.previewFactoryFormula).toHaveBeenCalledWith(expect.objectContaining({ id: 'custom/team', source: expect.stringContaining('version: 2') }), expect.anything());

		expect(await screen.findByRole('alert', { name: 'Formula diagnostics' })).toHaveTextContent('composition child is missing binding for goal');
		expect(screen.getByRole('alert', { name: 'Formula diagnostics' })).toHaveTextContent('composition child binding initial_project is unresolved');
	});

	it('clears Formula diagnostics after saving a corrected revision', async () => {
		const user = userEvent.setup();
		vi.mocked(api.previewFactoryFormula).mockResolvedValue({ valid: false, errors: ['composition child creates a composition cycle'] } as never);
		vi.mocked(api.saveFactoryFormula).mockResolvedValue({ id: 'custom/team', version: 1, valid: true } as never);
		renderFactory(<MemoryRouter><FactoryConfiguration /></MemoryRouter>);
		await user.type(screen.getByLabelText('Custom Formula ID'), 'custom/team');

		await user.click(screen.getByRole('button', { name: 'Preview Formula' }));
		await screen.findByRole('alert', { name: 'Formula diagnostics' });
		await user.click(screen.getByRole('button', { name: 'Save immutable revision' }));

		expect(await screen.findByText('Formula saved: custom/team@1')).toBeInTheDocument();
		expect(screen.queryByRole('alert', { name: 'Formula diagnostics' })).not.toBeInTheDocument();
	});
});
