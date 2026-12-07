// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api, postJSON } from '../lib/api';
import { FactoryEpicModels } from './FactoryEpicModels';
import { useFactoryImplementationModel } from './useFactoryImplementationModel';
import type { FactoryEpicWithModels } from './useFactoryEpicModels';

vi.mock('../lib/api', () => ({ api: { prepareSession: vi.fn(), sessionModels: vi.fn() }, postJSON: vi.fn() }));

const epic = { id: 'epic/1', initialProject: '/repo', status: 'open', models: { plan: 'p/fable' } } as FactoryEpicWithModels;
const catalog = { platform: 'opencode', agents: [], commands: [], liveConnection: true, models: { hasProviders: true, models: ['fable', 'sol', 'terra'].map((model) => ({ provider: 'p', model, isAvailable: true })) } };
function mount(ui: React.ReactNode) {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

describe('epic models', () => {
	beforeEach(() => { vi.clearAllMocks(); vi.mocked(api.prepareSession).mockResolvedValue(catalog); });
	it('keeps identical models from separate named platforms selectable', async () => {
		vi.mocked(api.prepareSession).mockResolvedValue({ ...catalog, models: { hasProviders: true, models: [
			{ platform: 'cnx_work', platformName: 'Work', provider: 'p', model: 'same' },
			{ platform: 'cnx_home', platformName: 'Home', provider: 'p', model: 'same' },
		] } });
		mount(<FactoryEpicModels epic={epic} />);
		const user = userEvent.setup();
		await user.click(screen.getByRole('combobox', { name: 'Implementation model' }));
		await user.click(await screen.findByRole('tab', { name: 'Home' }));
		await user.click(screen.getByRole('option', { name: /p\/same/ }));
		expect(postJSON).toHaveBeenCalledWith('/api/factory/epics/epic%2F1/models', { plan: 'p/fable', implementation: 'cnx_home:p/same' });
	});

	it('allows an unlisted model ID when discovery fails and offers restart guidance', async () => {
		vi.mocked(api.prepareSession).mockRejectedValue(new Error('offline'));
		mount(<FactoryEpicModels epic={epic} />);
		await screen.findByText(/Could not load models/);
		const user = userEvent.setup();
		await user.click(screen.getByRole('combobox', { name: 'Verification model' }));
		await user.keyboard('spark/qwen-flash');
		await user.click(await screen.findByRole('option', { name: 'Use spark/qwen-flash' }));
		expect(postJSON).toHaveBeenCalledWith('/api/factory/epics/epic%2F1/models', { plan: 'p/fable', verification: 'spark/qwen-flash' });
		expect(screen.getByText(/Restart the project.*OpenCode instance/)).toBeInTheDocument();
		vi.mocked(api.prepareSession).mockResolvedValue(catalog);
		await user.click(screen.getByRole('button', { name: 'Refresh models' }));
		await waitFor(() => expect(screen.queryByText(/Could not load models/)).not.toBeInTheDocument());
	});

	it('keeps a successful project catalog selectable when another project fails', async () => {
		vi.mocked(api.prepareSession).mockImplementation(async ({ directory }) => {
			if (directory === '/offline') throw new Error('offline');
			return { ...catalog, liveConnection: false, models: { hasProviders: false, models: [{ provider: 'spark', model: 'qwen-flash', isAvailable: false }] } };
		});
		mount(<FactoryEpicModels epic={{ ...epic, projects: [{ path: '/offline', removable: true }, { path: '/duplicate', removable: true }] }} />);
		await screen.findByText(/Could not load models/);
		const user = userEvent.setup();
		await user.click(screen.getByRole('combobox', { name: 'Implementation model' }));
		expect(screen.getAllByRole('option', { name: 'spark/qwen-flash' })).toHaveLength(1);
		expect(screen.queryByText('provider disconnected')).not.toBeInTheDocument();
		await user.click(screen.getByRole('option', { name: 'spark/qwen-flash' }));
		expect(postJSON).toHaveBeenCalledWith('/api/factory/epics/epic%2F1/models', { plan: 'p/fable', implementation: 'spark/qwen-flash' });
	});

	it('locks the approval picker to the epic implementation model', () => {
		function Probe() {
			const { model, locked } = useFactoryImplementationModel({ ...epic, planGate: { issueId: 'g', proposalRevision: 1, proposalHash: 'h', resolution: 'open' }, models: { implementation: 'p/sol' } } as FactoryEpicWithModels);
			return <span>{model}:{String(locked)}</span>;
		}
		mount(<Probe />);
		expect(screen.getByText('p/sol:true')).toBeInTheDocument();
	});
});
