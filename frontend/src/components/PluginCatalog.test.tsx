// @vitest-environment jsdom
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, useLocation, useNavigate } from 'react-router-dom';
import { beforeEach, expect, it, vi } from 'vitest';
import { renderWithQuery } from '../test/renderWithQuery';
import { api } from '../lib/api';
import { APIError } from '../lib/api.requests';
import { plugins, type PluginRegistration } from '../lib/plugins';
import { ConfirmProvider } from './ConfirmDialog';
import { PluginSettings } from './PluginSettings';

vi.mock('../lib/api', () => ({ api: { capabilities: vi.fn(), projects: vi.fn() } }));
vi.mock('../lib/pluginInstall', async (original) => ({
  ...await original<typeof import('../lib/pluginInstall')>(), pluginInstall: { updates: async () => [] },
}));
vi.mock('../lib/plugins', () => ({
  plugins: { list: vi.fn(), discovery: vi.fn(), rescan: vi.fn(), mutate: vi.fn(), stderr: vi.fn() },
  hasConversationCapability: () => false, hasAgentTools: () => false,
}));

function registration(name: string, enabled = true, status = 'ready'): PluginRegistration {
  return { ownerId: 'local', approval: 'approval', checksum: 'checksum', enabled, removed: false, grants: [],
    description: { id: `org.example.${name.toLowerCase()}`, name, version: '1.0', scope: 'owner',
      settings: [{ key: 'url', label: 'Server URL', type: 'string' }] },
    configuration: { values: { url: 'https://example.com' }, secrets: {} }, health: { status, restartCount: 0 } };
}
function Location() {
  const location = useLocation();
  const navigate = useNavigate();
  return <><output aria-label="Current URL">{location.search}</output><button onClick={() => navigate(-1)}>Back</button><button onClick={() => navigate(1)}>Forward</button></>;
}
function renderCatalog(query = '') {
  return renderWithQuery(<MemoryRouter initialEntries={[`/settings?group=plugins${query}`]}>
    <ConfirmProvider><PluginSettings /><Location /></ConfirmProvider>
  </MemoryRouter>);
}
beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(api.capabilities).mockResolvedValue({ platforms: [], hosts: ['local', 'remote'].map((remoteId) => ({
    remoteId, remoteName: remoteId, pluginManagement: true,
    capabilities: { gitDiff: false, worktrees: false, tmux: false, projects: false, sessionLaunch: false, judgeModel: false, mcpConfig: false },
  })) });
  vi.mocked(plugins.list).mockResolvedValue([registration('Forgejo'), registration('Slack', false, 'disabled'), registration('Sentry', true, 'unhealthy')]);
  vi.mocked(plugins.discovery).mockResolvedValue([]);
  vi.mocked(plugins.mutate).mockResolvedValue({});
  vi.mocked(plugins.stderr).mockResolvedValue({ stderr: '' });
});

it('searches names and IDs, filters status and clears an empty search without losing host scope', async () => {
  renderCatalog('&ownerId=remote');
  await screen.findByRole('link', { name: 'Forgejo' });
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'org.example.slack' } });
  expect(screen.getByRole('link', { name: 'Slack' })).toBeVisible();
  expect(screen.queryByRole('link', { name: 'Forgejo' })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'Needs attention 1' }));
  expect(screen.getByText('No matching plugins')).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }));
  expect(screen.getByRole('link', { name: 'Forgejo' })).toBeVisible();
  expect(screen.getByLabelText('Current URL')).toHaveTextContent('ownerId=remote');
  expect(screen.getByLabelText('Current URL')).toHaveTextContent('group=plugins');
});

it('restores linked plugin tabs and closes with browser Back', async () => {
  renderCatalog('&ownerId=remote&plugin=org.example.sentry&pluginTab=diagnostics');
  expect(await screen.findByRole('dialog', { name: 'Sentry' })).toBeVisible();
  expect(screen.getByRole('tab', { name: 'Diagnostics' })).toHaveAttribute('aria-selected', 'true');
  expect(screen.getByRole('button', { name: 'Restart' })).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Close plugin details' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  fireEvent.click(screen.getByRole('link', { name: 'Forgejo' }));
  await screen.findByRole('dialog', { name: 'Forgejo' });
  fireEvent.click(screen.getByRole('button', { name: 'Back' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
});

it('warns before discarding configuration on close or tab change', async () => {
  renderCatalog('&plugin=org.example.forgejo');
  await screen.findByLabelText('Server URL');
  fireEvent.change(screen.getByLabelText('Server URL'), { target: { value: 'https://changed.com' } });
  fireEvent.click(screen.getByRole('button', { name: 'Close plugin details' }));
  expect(await screen.findByRole('dialog', { name: 'Discard unsaved changes?' })).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Keep editing' }));
  expect(screen.getByLabelText('Server URL')).toHaveValue('https://changed.com');
  fireEvent.mouseDown(screen.getByRole('tab', { name: 'Diagnostics' }), { button: 0, ctrlKey: false });
  fireEvent.click(await screen.findByRole('button', { name: 'Discard changes' }));
  await waitFor(() => expect(screen.getByRole('tab', { name: 'Diagnostics' })).toHaveAttribute('aria-selected', 'true'));
  fireEvent.click(screen.getByRole('button', { name: 'Close plugin details' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'sentry' } });
  expect(screen.getByRole('link', { name: 'Sentry' })).toBeVisible();
});

it('paginates large lists and resets pagination when searching', async () => {
  vi.mocked(plugins.list).mockResolvedValue(Array.from({ length: 45 }, (_, index) => registration(`Plugin ${String(index).padStart(2, '0')}`)));
  renderCatalog();
  await screen.findByRole('link', { name: 'Plugin 00' });
  expect(screen.getAllByRole('link')).toHaveLength(20);
  expect(screen.getByRole('button', { name: 'Previous' })).toBeDisabled();
  fireEvent.click(screen.getByRole('button', { name: 'Next' }));
  expect(screen.getByRole('link', { name: 'Plugin 20' })).toBeVisible();
  expect(screen.getByLabelText('Current URL')).toHaveTextContent('pluginPage=2');
  fireEvent.click(screen.getByRole('button', { name: 'Next' }));
  expect(screen.getAllByRole('link')).toHaveLength(5);
  expect(screen.getByRole('button', { name: 'Next' })).toBeDisabled();
  fireEvent.click(screen.getByRole('button', { name: 'Previous' }));
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'Plugin 01' } });
  expect(screen.getByRole('link', { name: 'Plugin 01' })).toBeVisible();
  expect(screen.queryByRole('button', { name: 'Next' })).not.toBeInTheDocument();
});

it('filters enabled and disabled registrations and flags missing grants or executables', async () => {
  const removed = registration('Removed', false, 'disabled'); removed.removed = true;
  const grants = registration('Grants'); grants.description.requestedGrants = ['ui.app'];
  vi.mocked(plugins.list).mockResolvedValue([removed, grants, registration('Starting', true, 'starting'), registration('Conflict', false, 'conflict')]);
  renderCatalog();
  await screen.findByRole('link', { name: 'Removed' });
  fireEvent.click(screen.getByRole('button', { name: 'Needs attention 3' }));
  expect(screen.getAllByRole('link')).toHaveLength(3);
  expect(screen.queryByRole('link', { name: 'Starting' })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'Disabled 2' }));
  expect(screen.getAllByRole('link')).toHaveLength(2);
  fireEvent.click(screen.getByRole('button', { name: 'Enabled 2' }));
  expect(screen.getByRole('link', { name: 'Starting' })).toBeVisible();
});

it('opens rows except while selecting text and restores the list when dismissed', async () => {
  renderCatalog();
  const link = await screen.findByRole('link', { name: 'Forgejo' });
  const selection = vi.spyOn(window, 'getSelection').mockReturnValue({ toString: () => 'Forgejo' } as Selection);
  fireEvent.click(link.closest('tr')!);
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  selection.mockRestore();
  fireEvent.click(link.closest('tr')!);
  expect(screen.getByRole('dialog', { name: 'Forgejo' })).toBeVisible();
  fireEvent.keyDown(window, { key: 'Escape' });
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
});

it('handles stale plugin links and invalid tabs without choosing a different plugin', async () => {
  renderCatalog('&plugin=missing');
  expect(await screen.findByText('Plugin is no longer available')).toBeVisible();
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }));
  expect(screen.getByLabelText('Current URL')).not.toHaveTextContent('plugin=');
});

it('preserves unsaved secrets outside the URL and closes after explicit discard', async () => {
  const plugin = registration('Secret');
  plugin.description.settings = [{ key: 'token', label: 'Token', type: 'string', secret: true }];
  vi.mocked(plugins.list).mockResolvedValue([plugin]);
  renderCatalog('&plugin=org.example.secret');
  await screen.findByLabelText('Token');
  fireEvent.change(screen.getByLabelText('Token'), { target: { value: 'never-in-url' } });
  expect(screen.getByLabelText('Current URL')).not.toHaveTextContent('never-in-url');
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Discard changes' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
});

it('shows plugin branding and a header toggle that still reviews enabling permissions', async () => {
  const plugin = registration('Forgejo', false, 'disabled');
  plugin.description.icon = { bootstrap: 'git' };
  plugin.description.requestedGrants = ['context.project'];
  vi.mocked(plugins.list).mockResolvedValue([plugin]);
  renderCatalog('&plugin=org.example.forgejo');
  const dialog = await screen.findByRole('dialog', { name: 'Forgejo' });
  expect(dialog.querySelector('.bi-git')).toBeInTheDocument();
  fireEvent.click(screen.getByRole('checkbox', { name: 'Enable Forgejo' }));
  expect(screen.getByRole('dialog', { name: 'Review grants before enabling' })).toBeVisible();
  expect(screen.getByText(/Approve checksum/)).toBeVisible();
  expect(plugins.mutate).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: 'Approve grants and enable' }));
  await waitFor(() => expect(plugins.mutate).toHaveBeenCalledWith('local', plugin.description.id, 'enable', {
    approval: 'approval', grants: ['context.project'],
  }));
});

it('opens a dedicated logs panel straight from the drawer header', async () => {
  vi.mocked(plugins.stderr).mockResolvedValue({ stderr: '10:42 Connected to server' });
  renderCatalog('&ownerId=remote&plugin=org.example.forgejo');
  fireEvent.click(await screen.findByRole('button', { name: 'View logs' }));
  await waitFor(() => expect(screen.getByLabelText('Recent stderr')).toHaveTextContent('10:42 Connected to server'));
  expect(screen.getByRole('button', { name: 'Refresh logs' })).toBeVisible();
  expect(screen.getByRole('button', { name: 'Copy logs' })).toBeEnabled();
  expect(plugins.stderr).toHaveBeenCalledWith('remote', 'org.example.forgejo');
});

it('keeps a failed disable visible without claiming the plugin is off', async () => {
  vi.mocked(plugins.mutate).mockRejectedValue(new Error('private detail'));
  renderCatalog('&plugin=org.example.forgejo');
  fireEvent.click(await screen.findByRole('checkbox', { name: 'Enable Forgejo' }));
  expect(await screen.findByRole('alert')).toHaveTextContent('Could not disable plugin');
  expect(screen.getByRole('checkbox', { name: 'Enable Forgejo' })).toBeChecked();
  expect(screen.queryByText('private detail')).not.toBeInTheDocument();
});

it('preserves settings and secrets when dirty Back is declined, then allows Back after discard', async () => {
  const plugin = registration('Forgejo');
  plugin.description.settings!.push({ key: 'token', label: 'Token', type: 'string', secret: true });
  vi.mocked(plugins.list).mockResolvedValue([plugin]);
  renderCatalog();
  fireEvent.click(await screen.findByRole('link', { name: 'Forgejo' }));
  fireEvent.change(screen.getByLabelText('Server URL'), { target: { value: 'https://draft.example.com' } });
  fireEvent.change(screen.getByLabelText('Token'), { target: { value: 'unsaved-secret' } });
  fireEvent.click(screen.getByRole('button', { name: 'Back' }));
  expect(await screen.findByRole('dialog', { name: 'Discard unsaved changes?' })).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Keep editing' }));
  await waitFor(() => expect(screen.getByLabelText('Current URL')).toHaveTextContent('plugin=org.example.forgejo'));
  expect(screen.getByLabelText('Server URL')).toHaveValue('https://draft.example.com');
  expect(screen.getByLabelText('Token')).toHaveValue('unsaved-secret');
  fireEvent.click(screen.getByRole('button', { name: 'Back' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Discard changes' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  fireEvent.click(screen.getByRole('button', { name: 'Forward' }));
  await screen.findByRole('dialog', { name: 'Forgejo' });
  expect(screen.getByLabelText('Server URL')).toHaveValue('https://example.com');
  expect(screen.getByLabelText('Token')).toHaveValue('');
});


function withPending() {
  const plugin = registration('Forgejo');
  plugin.pending = { approval: 'reviewed-new', checksum: 'new-checksum',
    description: { ...plugin.description, version: '2.0', requestedGrants: ['context.owner'] } };
  return plugin;
}

it('offers a version found by a rescan as an install action', async () => {
  vi.mocked(plugins.rescan).mockResolvedValue([withPending()]);
  renderCatalog();
  await screen.findByRole('link', { name: 'Forgejo' });
  fireEvent.click(screen.getByRole('button', { name: 'Rescan plugins' }));
  expect(await screen.findByText('New version ready to install')).toBeVisible();
  expect(plugins.mutate).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('link', { name: 'Forgejo' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Install new version' }));
  const review = await screen.findByRole('dialog', { name: 'Install the new version of Forgejo?' });
  expect(review).toHaveTextContent('Version 1.0 → 2.0');
  expect(review).toHaveTextContent('new-checksum');
  expect(review).toHaveTextContent('New grants requested: context.owner');
  expect(review).toHaveTextContent('stay disabled until you review and enable it');
  fireEvent.click(within(review).getByRole('button', { name: 'Install new version' }));
  await waitFor(() => expect(plugins.mutate).toHaveBeenCalledWith('local', 'org.example.forgejo', 'install-new', { approval: 'reviewed-new' }));
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Install new version' })).not.toBeInTheDocument());
});

it('installs nothing when cancelled and explains a file that changed after the scan', async () => {
  vi.mocked(plugins.list).mockResolvedValue([withPending()]);
  vi.mocked(plugins.mutate).mockRejectedValue(new APIError('conflict', 409));
  renderCatalog('&plugin=org.example.forgejo&pluginTab=diagnostics');
  fireEvent.click(await screen.findByRole('button', { name: 'Install new version' }));
  fireEvent.click(within(await screen.findByRole('dialog', { name: /Install the new version/ })).getByRole('button', { name: 'Cancel' }));
  await waitFor(() => expect(screen.queryByRole('dialog', { name: /Install the new version/ })).not.toBeInTheDocument());
  expect(plugins.mutate).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: 'Restart' }));
  expect(await screen.findByText(/Install the new version, then retry/)).toBeVisible();
  fireEvent.click(screen.getByRole('button', { name: 'Install new version' }));
  fireEvent.click(within(await screen.findByRole('dialog', { name: /Install the new version/ })).getByRole('button', { name: 'Install new version' }));
  expect(await screen.findByText(/changed since the last scan/)).toBeVisible();
});

it('says before installing when the new version needs settings', async () => {
  const plugin = withPending();
  plugin.pending!.description = { ...plugin.description, version: '2.0', scope: 'hub',
    settings: [{ key: 'token', label: 'API token', type: 'string', secret: true, required: true }] };
  vi.mocked(plugins.list).mockResolvedValue([plugin]);
  renderCatalog('&plugin=org.example.forgejo');
  fireEvent.click(await screen.findByRole('button', { name: 'Install new version' }));
  const review = await screen.findByRole('dialog', { name: /Install the new version/ });
  expect(review).toHaveTextContent('Execution scope changes from owner to hub.');
  expect(review).toHaveTextContent('API token is required and is not configured.');
  expect(review).toHaveTextContent('stay disabled until you complete its settings and enable it');
});

it('does not warn about an interruption when the new version is compatible', async () => {
  const plugin = withPending();
  plugin.pending!.description = { ...plugin.description, version: '2.0' };
  vi.mocked(plugins.list).mockResolvedValue([plugin]);
  renderCatalog('&plugin=org.example.forgejo');
  fireEvent.click(await screen.findByRole('button', { name: 'Install new version' }));
  expect(await screen.findByRole('dialog', { name: /Install the new version/ })).not.toHaveTextContent('stay disabled');
});
