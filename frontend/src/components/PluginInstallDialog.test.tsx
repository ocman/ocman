// @vitest-environment jsdom
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { beforeEach, expect, it, vi } from 'vitest';
import { renderWithQuery } from '../test/renderWithQuery';
import { api } from '../lib/api';
import { APIError } from '../lib/api.requests';
import { plugins, type PluginRegistration } from '../lib/plugins';
import { pluginInstall, type PluginInstallPlan, type PluginInstallStatus, type PluginUpdate } from '../lib/pluginInstall';
import { ConfirmProvider } from './ConfirmDialog';
import { PluginSettings } from './PluginSettings';

vi.mock('../lib/api', () => ({ api: { capabilities: vi.fn(), projects: vi.fn() } }));
vi.mock('../lib/plugins', () => ({
  plugins: { list: vi.fn(), discovery: vi.fn(), rescan: vi.fn(), mutate: vi.fn(), stderr: vi.fn() },
  hasConversationCapability: () => false, hasAgentTools: () => false,
}));
vi.mock('../lib/pluginInstall', async (original) => ({
  ...await original<typeof import('../lib/pluginInstall')>(),
  pluginInstall: { preview: vi.fn(), start: vi.fn(), status: vi.fn(), updates: vi.fn(), checkUpdates: vi.fn() },
}));

const id = 'org.example.notes';
function registration(enabled: boolean): PluginRegistration {
  return { ownerId: 'local', approval: 'approval', checksum: 'checksum', enabled, removed: false, grants: [],
    description: { id, name: 'Notes', version: '1.0', scope: 'owner' },
    configuration: { values: {}, secrets: {} }, health: { status: enabled ? 'ready' : 'disabled', restartCount: 0 } };
}
const plan: PluginInstallPlan = {
  source: 'https://github.com/example/notes.git', version: 'v1.0.0', commit: 'a'.repeat(40), method: 'release', checksum: 'c'.repeat(64), review: 'reviewed',
  manifest: { id, name: 'Notes', description: 'Keep notes.', executable: 'ocman-plugin-notes', grants: ['ui.app'], build: { command: ['make', 'build'], output: 'ocman-plugin-notes' } },
};
const update: PluginUpdate = { pluginId: id, source: plan.source, method: 'release', version: 'v1.0.0', commit: plan.commit, installedAt: 1, available: true, latest: 'v2.0.0', checkedAt: 1 };

function renderSettings(query = '') {
  return renderWithQuery(<MemoryRouter initialEntries={[`/settings?group=plugins${query}`]}><ConfirmProvider><PluginSettings /></ConfirmProvider></MemoryRouter>);
}
async function check() {
  await screen.findByText('No plugins discovered.');
  fireEvent.click(screen.getByRole('button', { name: 'Install plugin' }));
  fireEvent.change(await screen.findByLabelText('Plugin repository'), { target: { value: ' example/notes ' } });
  fireEvent.click(screen.getByRole('button', { name: 'Check repository' }));
}

beforeEach(() => {
  vi.resetAllMocks();
  localStorage.clear();
  vi.mocked(api.capabilities).mockResolvedValue({ platforms: [], hosts: [{ remoteId: 'local', remoteName: 'This machine', pluginManagement: true,
    capabilities: { gitDiff: false, worktrees: false, tmux: false, projects: false, sessionLaunch: false, judgeModel: false, mcpConfig: false } }] });
  vi.mocked(plugins.list).mockResolvedValue([]);
  vi.mocked(plugins.discovery).mockResolvedValue([]);
  vi.mocked(plugins.mutate).mockResolvedValue({});
  vi.mocked(pluginInstall.status).mockResolvedValue({ id: '', status: 'idle' });
  vi.mocked(pluginInstall.updates).mockResolvedValue([]);
  vi.mocked(pluginInstall.preview).mockResolvedValue({ plan });
});

it('installs a reviewed release and opens the new plugin for approval', async () => {
  vi.mocked(pluginInstall.start).mockResolvedValue({ id: 'one', status: 'done', pluginId: id, needsReview: true });
  renderSettings();
  await check();
  expect(await screen.findByText(plan.checksum!)).toBeVisible();
  expect(screen.getByText('ui.app')).toBeVisible();
  expect(pluginInstall.start).not.toHaveBeenCalled();
  vi.mocked(plugins.list).mockResolvedValue([registration(false)]);
  fireEvent.click(screen.getByRole('button', { name: 'Install' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Review plugin' }));
  expect(pluginInstall.preview).toHaveBeenCalledWith('local', 'example/notes');
  expect(pluginInstall.start).toHaveBeenCalledWith('local', plan.source, 'reviewed');
  expect(await screen.findByRole('dialog', { name: 'Notes' })).toBeVisible();
  expect(screen.getByRole('tab', { name: 'Permissions' })).toHaveAttribute('aria-selected', 'true');
});

it('explains a source build, and blocks it while tools are missing', async () => {
  const source: PluginInstallPlan = { ...plan, method: 'source', checksum: undefined, fallback: 'The repository has no GitHub release.' };
  vi.mocked(pluginInstall.preview).mockResolvedValue({ plan: { ...source, missingTools: ['pnpm'] } });
  renderSettings();
  await check();
  expect(await screen.findByRole('note')).toHaveTextContent(/no GitHub release.*Building runs make build/);
  expect(screen.getByRole('alert')).toHaveTextContent('pnpm');
  expect(screen.getByRole('button', { name: 'Build and install' })).toBeDisabled();
  vi.mocked(pluginInstall.preview).mockResolvedValue({ plan: source });
  fireEvent.click(screen.getByRole('button', { name: 'Back' }));
  fireEvent.click(screen.getByRole('button', { name: 'Check repository' }));
  await waitFor(() => expect(screen.getByRole('button', { name: 'Build and install' })).toBeEnabled());
});

it('shows repository problems and request failures beside the form', async () => {
  vi.mocked(pluginInstall.preview).mockResolvedValue({ error: 'The repository has no ocman-plugin.yaml in its root.' });
  renderSettings();
  await check();
  expect(await screen.findByRole('alert')).toHaveTextContent('no ocman-plugin.yaml');
  for (const [status, text] of [[400, 'newer ocman'], [403, 'machine running ocman'], [503, 'Could not reach']] as const) {
    vi.mocked(pluginInstall.preview).mockRejectedValue(new APIError('no', status));
    fireEvent.click(screen.getByRole('button', { name: 'Check repository' }));
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent(text));
  }
  vi.mocked(pluginInstall.preview).mockResolvedValue({ plan });
  vi.mocked(pluginInstall.start).mockRejectedValue(new APIError('busy', 409));
  fireEvent.click(screen.getByRole('button', { name: 'Check repository' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Install' }));
  expect(await screen.findByRole('alert')).toHaveTextContent('Another plugin installation');
});

it('rejoins a running installation and shows why it failed', async () => {
  vi.mocked(pluginInstall.status).mockResolvedValueOnce({ id: 'one', status: 'running', phase: 'Building', log: 'compiling' })
    .mockResolvedValue({ id: 'one', status: 'failed', error: 'The build failed.', log: 'compiling\nerror' });
  renderSettings();
  await screen.findByText('No plugins discovered.');
  fireEvent.click(screen.getByRole('button', { name: 'Install plugin' }));
  expect(await screen.findByText(/Building…/)).toBeVisible();
  expect(await screen.findByRole('alert', {}, { timeout: 3000 })).toHaveTextContent('The build failed.');
  expect(screen.getByLabelText('Build output')).toHaveTextContent('compiling error');
  fireEvent.click(screen.getByRole('button', { name: 'Start again' }));
  expect(screen.getByLabelText('Plugin repository')).toBeVisible();
});

it('offers an available update from the list and the plugin drawer', async () => {
  vi.mocked(plugins.list).mockResolvedValue([registration(true)]);
  vi.mocked(pluginInstall.updates).mockResolvedValue([{ ...update, available: false }]);
  vi.mocked(pluginInstall.checkUpdates).mockResolvedValue([update]);
  vi.mocked(pluginInstall.start).mockResolvedValue({ id: 'one', status: 'done', pluginId: id });
  renderSettings();
  const button = await screen.findByRole('button', { name: 'Check for updates' });
  await waitFor(() => expect(button).toBeEnabled());
  expect(screen.queryByText('Update available')).not.toBeInTheDocument();
  fireEvent.click(button);
  expect(await screen.findByText('Update available')).toBeVisible();
  fireEvent.click(screen.getByRole('link', { name: 'Notes' }));
  expect(await screen.findByText(/v2.0.0 is available/)).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Update' }));
  expect(await screen.findByRole('dialog', { name: 'Update plugin' })).toBeVisible();
  expect(screen.getByLabelText('Plugin repository')).toHaveValue(plan.source);
  fireEvent.click(screen.getByRole('button', { name: 'Check repository' }));
  expect(await screen.findByText(/restarts with its current grants/)).toBeVisible();
  fireEvent.click(screen.getAllByRole('button', { name: 'Update' }).at(-1)!);
  vi.mocked(pluginInstall.updates).mockResolvedValue([{ ...update, version: 'v2.0.0', available: false }]);
  fireEvent.click(await screen.findByRole('button', { name: 'Done' }));
  await waitFor(() => expect(screen.queryByText('Update available')).not.toBeInTheDocument());
});

it('reports failed update checks without hiding the list', async () => {
  vi.mocked(plugins.list).mockResolvedValue([registration(true)]);
  vi.mocked(pluginInstall.updates).mockResolvedValue([{ ...update, available: false, modified: true, error: 'GitHub is limiting requests.' }]);
  vi.mocked(pluginInstall.checkUpdates).mockRejectedValue(new Error('offline'));
  renderSettings(`&plugin=${id}`);
  expect(await screen.findByText('Could not check 1 plugin for updates')).toBeInTheDocument();
  expect(screen.getByRole('button', { name: 'Reinstall' })).toBeVisible();
  fireEvent.click(screen.getByText('Check for updates'));
  expect(await screen.findByText(/Could not check for plugin updates/)).toBeInTheDocument();
  expect(screen.getByText('Notes', { selector: 'a' })).toBeInTheDocument();
});

it('uninstalls a disabled plugin after confirmation', async () => {
  vi.mocked(plugins.list).mockResolvedValue([registration(false)]);
  renderSettings(`&plugin=${id}&pluginTab=permissions`);
  fireEvent.click(await screen.findByRole('button', { name: 'Uninstall' }));
  expect(plugins.mutate).not.toHaveBeenCalled();
  fireEvent.click(await screen.findByRole('button', { name: 'Uninstall plugin' }));
  await waitFor(() => expect(plugins.mutate).toHaveBeenCalledWith('local', id, 'uninstall', undefined));
});

it.each([true, false])('deletes a plugin after confirmation (executable present: %s)', async (present) => {
  vi.mocked(plugins.list).mockResolvedValue([{ ...registration(present), removed: !present }]);
  renderSettings(`&plugin=${id}&pluginTab=permissions`);
  fireEvent.click(await screen.findByRole('button', { name: 'Delete plugin' }));
  expect(plugins.mutate).not.toHaveBeenCalled();
  vi.mocked(plugins.list).mockResolvedValue([]);
  const dialog = await screen.findByRole('dialog', { name: /Delete/ });
  fireEvent.click(within(dialog).getByRole('button', { name: 'Delete plugin' }));
  expect(await screen.findByText('No plugins discovered.')).toBeVisible();
  expect(plugins.mutate).toHaveBeenCalledWith('local', id, 'delete', { approval: registration(present).approval });
});

/** Starts an installation and closes the dialog while it runs. */
async function installAndClose() {
  vi.mocked(pluginInstall.start).mockImplementation(async () => {
    const status = { id: 'one', status: 'running', phase: 'Building', source: plan.source } as const;
    vi.mocked(pluginInstall.status).mockResolvedValue(status);
    return status;
  });
  const view = renderSettings();
  await check();
  fireEvent.click(await screen.findByRole('button', { name: 'Install' }));
  await screen.findByText(/You can close this window/);
  fireEvent.click(screen.getByRole('button', { name: 'Close' }));
  expect(await screen.findByRole('button', { name: 'Show progress' })).toBeVisible();
  return view;
}

it('refreshes the list and offers the review when a closed installation finishes', async () => {
  await installAndClose();
  vi.mocked(plugins.list).mockResolvedValue([registration(false)]);
  vi.mocked(pluginInstall.updates).mockClear();
  vi.mocked(pluginInstall.status).mockResolvedValue({ id: 'one', status: 'done', pluginId: id, needsReview: true });
  expect(await screen.findByRole('button', { name: 'Review plugin' }, { timeout: 3000 })).toBeVisible();
  expect(await screen.findByRole('link', { name: 'Notes' })).toBeVisible();
  expect(pluginInstall.updates).toHaveBeenCalled();
  expect(vi.mocked(pluginInstall.status).mock.lastCall?.slice(0, 2)).toEqual(['local', 'one']);
  fireEvent.click(screen.getByRole('button', { name: 'Review plugin' }));
  expect(await screen.findByRole('dialog', { name: 'Notes' })).toBeVisible();
  expect(screen.queryByText(/was installed/)).not.toBeInTheDocument();
});

it('keeps a failure across leaving Settings until it was seen', async () => {
  const view = await installAndClose();
  view.unmount();
  vi.mocked(pluginInstall.status).mockResolvedValue({ id: 'one', status: 'failed', error: 'The build failed.', log: 'broken' });
  const again = renderSettings();
  expect(await screen.findByText(/Plugin installation failed. The build failed./)).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Show details' }));
  expect(await screen.findByLabelText('Build output')).toHaveTextContent('broken');
  fireEvent.click(screen.getByRole('button', { name: 'Close' }));
  expect(screen.queryByText(/installation failed/)).not.toBeInTheDocument();
  again.unmount();
  renderSettings();
  await screen.findByText('No plugins discovered.');
  expect(screen.queryByText(/installation failed/)).not.toBeInTheDocument();
});

it('reports unreadable and lost installation results', async () => {
  localStorage.setItem('ocman-plugin-install:local', 'one');
  vi.mocked(pluginInstall.status).mockRejectedValue(new Error('offline'));
  renderSettings();
  expect(await screen.findByText(/Could not read the plugin installation progress/)).toBeVisible();
  vi.mocked(pluginInstall.status).mockResolvedValue({ id: 'one', status: 'idle' });
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  expect(await screen.findByText(/no longer has the result/)).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }));
  expect(screen.queryByText(/no longer has the result/)).not.toBeInTheDocument();
});

it('offers a retry when update information cannot be loaded', async () => {
  vi.mocked(plugins.list).mockResolvedValue([registration(true)]);
  vi.mocked(pluginInstall.updates).mockRejectedValueOnce(new APIError('down', 503)).mockResolvedValue([update]);
  renderSettings();
  expect(await screen.findByText('Could not load plugin update information.')).toBeVisible();
  expect(screen.getByRole('link', { name: 'Notes' })).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  expect(await screen.findByText('Update available')).toBeVisible();
  expect(screen.queryByText('Could not load plugin update information.')).not.toBeInTheDocument();
});

it('says when a host is too old for update checks', async () => {
  vi.mocked(pluginInstall.updates).mockRejectedValue(new APIError('unsupported', 400));
  renderSettings();
  expect(await screen.findByText(/Update checks need a newer ocman version on This machine/)).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument();
});

it('asks for a rescan when the executable was replaced before uninstalling', async () => {
  vi.mocked(plugins.list).mockResolvedValue([registration(false)]);
  vi.mocked(plugins.mutate).mockRejectedValue(new APIError('conflict', 409));
  renderSettings(`&plugin=${id}&pluginTab=permissions`);
  fireEvent.click(await screen.findByRole('button', { name: 'Uninstall' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Uninstall plugin' }));
  expect(await screen.findByText(/executable changed since the last scan/)).toBeVisible();
});

it('ignores a late lookup of another installation after starting one', async () => {
  let answer!: (status: PluginInstallStatus) => void;
  vi.mocked(pluginInstall.status).mockImplementationOnce(() => new Promise((resolve) => { answer = resolve; }))
    .mockResolvedValue({ id: 'mine', status: 'running', phase: 'Building' });
  vi.mocked(pluginInstall.start).mockResolvedValue({ id: 'mine', status: 'running', phase: 'Building' });
  renderSettings();
  await check();
  fireEvent.click(await screen.findByRole('button', { name: 'Install' }));
  await screen.findByText(/You can close this window/);
  await act(async () => answer({ id: 'other', status: 'running', phase: 'Downloading' }));
  expect(screen.getByText(/Building…/)).toBeVisible();
  expect(localStorage.getItem('ocman-plugin-install:local')).toBe('mine');
});

it('finishes refreshing the list after the result was dismissed', async () => {
  vi.mocked(plugins.list).mockResolvedValue([registration(true)]);
  vi.mocked(pluginInstall.updates).mockResolvedValue([update]);
  localStorage.setItem('ocman-plugin-install:local', 'one');
  vi.mocked(pluginInstall.status).mockResolvedValue({ id: 'one', status: 'running' });
  renderSettings();
  await screen.findByRole('link', { name: 'Notes' });
  let answer!: (catalog: PluginRegistration[]) => void;
  vi.mocked(plugins.list).mockImplementation(() => new Promise((resolve) => { answer = resolve; }));
  vi.mocked(pluginInstall.status).mockResolvedValue({ id: 'one', status: 'done', pluginId: id });
  fireEvent.click(await screen.findByRole('button', { name: 'Dismiss' }, { timeout: 3000 }));
  const renamed = registration(true);
  renamed.description.name = 'Notes two';
  await act(async () => answer([renamed]));
  expect(await screen.findByRole('link', { name: 'Notes two' })).toBeVisible();
});

it('offers a retry when a running installation cannot be looked up', async () => {
  vi.mocked(pluginInstall.status).mockRejectedValueOnce(new APIError('no', 403)).mockResolvedValue({ id: 'one', status: 'running', phase: 'Building' });
  renderSettings();
  await screen.findByText('No plugins discovered.');
  fireEvent.click(screen.getByRole('button', { name: 'Install plugin' }));
  expect(await screen.findByText(/Could not check for a running installation/)).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  expect(await screen.findByText(/Building…/)).toBeVisible();
});

it('rebuilds a plugin from its linked checkout without an update', async () => {
  const checkout = '/src/notes';
  vi.mocked(plugins.list).mockResolvedValue([registration(true)]);
  vi.mocked(pluginInstall.updates).mockResolvedValue([{ ...update, source: checkout, method: 'checkout', available: false }]);
  vi.mocked(pluginInstall.preview).mockResolvedValue({ plan: { ...plan, source: checkout, method: 'checkout', checksum: undefined } });
  vi.mocked(pluginInstall.start).mockResolvedValue({ id: 'one', status: 'done', pluginId: id });
  renderSettings(`&plugin=${id}`);
  fireEvent.click(await screen.findByRole('button', { name: 'Rebuild' }));
  expect(await screen.findByLabelText('Plugin repository')).toHaveValue(checkout);
  fireEvent.click(screen.getByRole('button', { name: 'Check repository' }));
  expect(await screen.findByRole('note')).toHaveTextContent(/uncommitted changes.*Building runs make build in that directory/);
  fireEvent.click(screen.getByRole('button', { name: 'Build and update' }));
  await waitFor(() => expect(pluginInstall.start).toHaveBeenCalledWith('local', checkout, 'reviewed'));
});
