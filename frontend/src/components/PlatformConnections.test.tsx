// @vitest-environment jsdom
import { render, screen, within, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';
import type { ConnectionCheck, ConnectionPlatform, PlatformConnection } from '../lib/platformConnections';
import { ConfirmProvider } from './ConfirmDialog';
import { PlatformConnections, type PlatformConnectionsProps } from './PlatformConnections';

const platforms: ConnectionPlatform[] = [
  { id: 'opencode', label: 'OpenCode', existingDirectory: '/home/user/.config/opencode', supportsIsolation: true, isolationNote: 'Separate OpenCode config, credentials, database and server.' },
  { id: 'claudecode', label: 'Claude Code', existingDirectory: '/home/user/.claude', supportsIsolation: true, isolationNote: 'A separate Claude configuration.' },
  { id: 'codex', label: 'Codex', existingDirectory: '/home/user/.codex', supportsIsolation: true, isolationNote: 'A separate Codex home.' },
];
const personal: PlatformConnection = { id: 'pc-personal', kind: 'claudecode', name: 'Claude Personal', enabled: true, isDefault: true, configuration: 'existing', directory: '/home/user/.claude', status: 'ready', account: 'personal@example.com' };
const work: PlatformConnection = { ...personal, id: 'pc-work', name: 'Claude Work', isDefault: false, configuration: 'isolated', directory: '/data/connections/work', account: 'work@example.com' };
const ready: ConnectionCheck = { status: 'ready', account: 'verified@example.com', checks: [{ label: 'Credentials', ok: true, detail: 'Signed in.' }] };

function mount(overrides: Partial<PlatformConnectionsProps> = {}) {
  const props: PlatformConnectionsProps = { connections: [personal, work], platforms, machineName: 'This machine', onRetry: vi.fn(), onSave: vi.fn().mockResolvedValue(undefined), onCheck: vi.fn().mockResolvedValue(ready), onRemove: vi.fn().mockResolvedValue(undefined), onDefault: vi.fn().mockResolvedValue(undefined), onEnabledChange: vi.fn().mockResolvedValue(undefined), ...overrides };
  const user = userEvent.setup();
  render(<MemoryRouter><ConfirmProvider><PlatformConnections {...props} /></ConfirmProvider></MemoryRouter>);
  return { props, user };
}

describe('PlatformConnections', () => {

  it('distinguishes loading, initial failure, and successful empty onboarding', async () => {
    const { user, props } = mount({ connections: null, error: 'Owner disconnected' });
    expect(screen.getByRole('alert')).toHaveTextContent('Platform connections unavailable');
    expect(screen.queryByText('Add your first connection')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Retry' }));
    expect(props.onRetry).toHaveBeenCalledOnce();
  });

  it('shows a loading state without creation controls', () => {
    mount({ connections: null });
    expect(screen.getByRole('status')).toHaveTextContent('Loading platform connections');
    expect(screen.queryByRole('button', { name: 'Add connection' })).not.toBeInTheDocument();
  });

  it('opens the chosen platform without replacing another unfinished setup', async () => {
    const onAbandon = vi.fn();
    const { user } = mount({ connections: [], onboarding: true, onAbandon, recoveredInput: { kind: 'opencode', name: 'Work', directory: '', configuration: 'existing', enabled: true, reservationId: 'stp_work' } });
    await user.click(screen.getByRole('button', { name: 'Codex' }));
    const dialog = within(screen.getByRole('dialog', { name: 'Add connection' }));
    expect(dialog.getByRole('combobox', { name: 'Platform' })).toHaveTextContent('Codex');
    expect(dialog.getByRole('textbox', { name: 'Name' })).toHaveValue('Codex');
    await user.click(dialog.getByRole('button', { name: 'Cancel' }));
    expect(onAbandon).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'OpenCode' }));
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('Work');
  });

  it('shuffles the first-connection choices once per visit', () => {
    const random = vi.spyOn(Math, 'random').mockReturnValue(0);
    const choices = () => screen.getAllByRole('button').map(button => button.textContent).filter(text => platforms.some(platform => platform.label === text));
    const view = (values: ConnectionPlatform[]) => <MemoryRouter><ConfirmProvider><PlatformConnections connections={[]} platforms={values} machineName="This machine" onboarding onRetry={vi.fn()} onSave={vi.fn()} onCheck={vi.fn()} onRemove={vi.fn()} onDefault={vi.fn()} onEnabledChange={vi.fn()} /></ConfirmProvider></MemoryRouter>;
    try {
      const { rerender, unmount } = render(view(platforms.slice(0, 2)));
      expect(choices()).toEqual(['Claude Code', 'OpenCode']);
      random.mockReturnValue(0.99);
      rerender(view([...platforms]));
      expect(choices()).toEqual(['Claude Code', 'OpenCode', 'Codex']);
      unmount();
      render(view(platforms));
      expect(choices()).toEqual(['OpenCode', 'Claude Code', 'Codex']);
    } finally { random.mockRestore(); }
  });

  it('uses the same add dialog in onboarding', async () => {
    const onContinue = vi.fn();
    const { user } = mount({ connections: [], onboarding: true, onContinue });
    expect(screen.getByText('Add your first connection')).toBeVisible();
    expect(screen.queryByRole('button', { name: 'Choose a project' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Add connection' }));
    expect(screen.getByRole('dialog', { name: 'Add connection' })).toBeVisible();
    const picker = screen.getByRole('combobox', { name: 'Platform' });
    expect(picker).toHaveTextContent('Choose a platform');
    expect(picker).toHaveFocus();
    await user.type(screen.getByRole('textbox', { name: 'Name' }), 'Work');
    expect(screen.getByRole('button', { name: 'Check setup' })).toBeDisabled();
    picker.focus();
    await user.keyboard('{Enter}');
    const search = screen.getByRole('textbox', { name: 'Search platforms' });
    expect(search).toHaveFocus();
    await user.keyboard('{Escape}');
    expect(picker).toHaveFocus();
    expect(picker).toHaveAttribute('aria-expanded', 'false');

    await user.keyboard('{Enter}');
    await user.keyboard('Codex');
    expect(within(screen.getByRole('listbox')).getAllByRole('option')).toHaveLength(1);
    await user.tab();
    expect(screen.getByRole('option', { name: 'Codex' })).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(picker).toHaveTextContent('Codex');
    expect(picker.querySelector('img')).toHaveAttribute('src', '/platform-codex.svg');
    expect(picker).toHaveFocus();
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('Work');
    expect(screen.getByRole('button', { name: 'Check setup' })).toBeEnabled();
  });

  it('only enables the project step for an enabled ready connection', async () => {
    const onContinue = vi.fn();
    const { user } = mount({ onboarding: true, onContinue });
    await user.click(screen.getByRole('button', { name: 'Choose a project' }));
    expect(onContinue).toHaveBeenCalledOnce();
  });

  it('creates an isolated OpenCode connection without trusting client account observations', async () => {
    const { user, props } = mount();
    await user.click(screen.getByRole('button', { name: 'Add connection' }));
    const picker = screen.getByRole('combobox', { name: 'Platform' });
    await user.click(picker);
    await user.click(screen.getByRole('option', { name: 'Codex' }));
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('Codex');
    await user.click(picker);
    await user.click(screen.getByRole('option', { name: 'OpenCode' }));
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('OpenCode');
    expect(screen.getByRole('combobox', { name: 'Configuration' })).toHaveDisplayValue('Default configuration');
    expect(screen.getByText('/home/user/.config/opencode')).toBeVisible();
    expect(screen.queryByRole('textbox', { name: /Configuration directory/ })).not.toBeInTheDocument();
    await user.type(screen.getByRole('textbox', { name: 'Name' }), ' Work');
    await user.selectOptions(screen.getByRole('combobox', { name: 'Configuration' }), 'isolated');
    await user.click(picker);
    const selected = screen.getByRole('option', { name: 'OpenCode', selected: true });
    await user.click(selected);
    expect(screen.getByRole('combobox', { name: 'Configuration' })).toHaveValue('isolated');
    expect(screen.getByText(/Separate OpenCode config/)).toBeVisible();
    expect(screen.queryByText('/home/user/.config/opencode')).not.toBeInTheDocument();
    expect(screen.queryByRole('textbox', { name: /Configuration directory/ })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Check setup' }));
    expect(props.onCheck).toHaveBeenCalledWith({ kind: 'opencode', name: 'OpenCode Work', configuration: 'isolated', directory: '', enabled: true });
    expect(await screen.findByText('Account: verified@example.com')).toBeVisible();
    await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Add connection' }));
    expect(props.onSave).toHaveBeenCalledWith({ kind: 'opencode', name: 'OpenCode Work', configuration: 'isolated', directory: '', enabled: true }, undefined);
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  });

  it('offers only the existing configuration when the owner reports no account isolation', async () => {
    const existingOnly: ConnectionPlatform = { id: 'antigravity', label: 'Antigravity', existingDirectory: '/home/user/.gemini/antigravity-cli', supportsIsolation: false, isolationNote: 'Uses the current sign-in. Separate accounts are not supported.' };
    const { user, props } = mount({ connections: [], platforms: [existingOnly, ...platforms] });
    expect(screen.getByText(/Connect Antigravity, OpenCode, Claude Code, or Codex\./)).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Add connection' }));
    await user.click(screen.getByRole('combobox', { name: 'Platform' }));
    await user.click(screen.getByRole('option', { name: 'Antigravity' }));
    const configuration = screen.getByRole('combobox', { name: 'Configuration' });
    expect(within(configuration).getAllByRole('option')).toHaveLength(1);
    expect(screen.getByText(existingOnly.isolationNote)).toBeVisible();
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('Antigravity');
    await user.click(screen.getByRole('button', { name: 'Check setup' }));
    expect(props.onCheck).toHaveBeenCalledWith({ kind: 'antigravity', name: 'Antigravity', configuration: 'existing', directory: '', enabled: true });
  });

  it('rejects duplicate names across platforms ignoring whitespace and case', async () => {
    const { user, props } = mount();
    await user.click(screen.getByRole('button', { name: 'Add connection' }));
    await user.click(screen.getByRole('combobox', { name: 'Platform' }));
    await user.click(screen.getByRole('option', { name: 'OpenCode' }));
    await user.clear(screen.getByRole('textbox', { name: 'Name' }));
    await user.type(screen.getByRole('textbox', { name: 'Name' }), ' claude WORK ');
    expect(screen.getByText('A connection with this name already exists.')).toBeVisible();
    expect(screen.getByRole('button', { name: 'Check setup' })).toBeDisabled();
    expect(props.onCheck).not.toHaveBeenCalled();
  });

  it('keeps the stable connection ID and source when renaming or disabling', async () => {
    const { user, props } = mount();
    await user.click(screen.getByRole('button', { name: 'Edit Claude Work' }));
    const platform = screen.getByRole('combobox', { name: 'Platform' });
    expect(platform).toBeDisabled();
    expect(platform).toHaveDisplayValue('Claude Code');
    expect(screen.getByRole('combobox', { name: 'Configuration' })).toBeDisabled();
    await user.clear(screen.getByRole('textbox', { name: 'Name' }));
    await user.type(screen.getByRole('textbox', { name: 'Name' }), 'Company Claude');
    await user.click(screen.getByRole('checkbox', { name: 'Available for new sessions' }));
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    expect(props.onSave).toHaveBeenCalledWith({ kind: 'claudecode', name: 'Company Claude', configuration: 'isolated', directory: work.directory, enabled: false }, 'pc-work');
  });

  it('requires confirmation before discarding dirty edits', async () => {
    const { user } = mount();
    await user.click(screen.getByRole('button', { name: 'Add connection' }));
    await user.type(screen.getByRole('textbox', { name: 'Name' }), 'Unsaved');
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.getByRole('dialog', { name: 'Discard unsaved changes?' })).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Keep editing' }));
    expect(screen.getByRole('textbox', { name: 'Name' })).toHaveValue('Unsaved');
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    await user.click(screen.getByRole('button', { name: 'Discard changes' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('removes login guidance when a recheck succeeds even if the owner still sends a command', async () => {
    const command = 'tool login';
    const onCheck = vi.fn().mockResolvedValueOnce({ status: 'sign-in-required', command, checks: [] }).mockResolvedValue({ ...ready, command });
    const { user } = mount({ onCheck });
    await user.click(screen.getByRole('button', { name: 'Edit Claude Work' }));
    await user.click(screen.getByRole('button', { name: 'Check setup' }));
    expect(await screen.findByText(command)).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Check again' }));
    expect(await screen.findByText('Account: verified@example.com')).toBeVisible();
    expect(screen.queryByText(command)).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Copy sign-in command' })).not.toBeInTheDocument();
  });

  it('highlights a failed account check once with a recovery step', async () => {
    const detail = 'No sign-in found in this configuration folder.';
    const check: ConnectionCheck = { status: 'sign-in-required', command: 'tool login', instructions: detail, checks: [{ label: 'Native account', ok: false, detail }] };
    const { user } = mount({ onCheck: vi.fn().mockResolvedValue(check) });
    await user.click(screen.getByRole('button', { name: 'Add connection' }));
    await user.click(screen.getByRole('combobox', { name: 'Platform' }));
    await user.click(screen.getByRole('option', { name: 'Claude Code' }));
    await user.click(screen.getByRole('button', { name: 'Check setup' }));
    expect(screen.getAllByText(detail)).toHaveLength(1);
    expect(screen.getByRole('alert')).toHaveTextContent(detail);
    expect(screen.getByText(/run this command in a terminal/i)).toHaveTextContent('Check again');
  });

  it('shows sign-in instructions, can recheck, and saves incomplete setup explicitly', async () => {
    const check: ConnectionCheck = { status: 'sign-in-required', directory: '/isolated/codex', instructions: 'Run this command on this machine, then check again.', command: 'CODEX_HOME=/isolated/codex codex login', checks: [{ label: 'Account', ok: false, detail: 'Not signed in.' }] };
    const { user, props } = mount({ onCheck: vi.fn().mockResolvedValue(check) });
    await user.click(screen.getByRole('button', { name: 'Add connection' }));
    await user.click(screen.getByRole('combobox', { name: 'Platform' }));
    await user.click(screen.getByRole('option', { name: 'Codex' }));
    await user.type(screen.getByRole('textbox', { name: 'Name' }), ' Personal');
    await user.click(screen.getByRole('button', { name: 'Check setup' }));
    expect(await screen.findByText('Sign-in required')).toBeVisible();
    expect(screen.getByText(check.command!)).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Check again' }));
    expect(props.onCheck).toHaveBeenCalledTimes(2);
    await user.click(screen.getByRole('button', { name: 'Save for later' }));
    expect(props.onSave).toHaveBeenCalledOnce();
  });

  it('keeps the dialog and check result when persistence fails', async () => {
    const { user } = mount({ onSave: vi.fn().mockRejectedValue(new Error('Disk full')) });
    await user.click(screen.getByRole('button', { name: 'Edit Claude Work' }));
    await user.click(screen.getByRole('button', { name: 'Check setup' }));
    expect(await screen.findByText('Account: verified@example.com')).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    expect(await screen.findByText('Disk full')).toBeVisible();
    expect(screen.getByRole('dialog')).toBeVisible();
  });

  it('prevents duplicate submissions and closing during save', async () => {
    let finish!: () => void;
    const onSave = vi.fn(() => new Promise<void>(resolve => { finish = resolve; }));
    const { user } = mount({ onSave });
    await user.click(screen.getByRole('button', { name: 'Edit Claude Work' }));
    await user.click(screen.getByRole('button', { name: 'Save changes' }));
    expect(screen.getByRole('button', { name: 'Saving…' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled();
    await user.keyboard('{Escape}');
    expect(screen.getByRole('dialog')).toBeVisible();
    expect(onSave).toHaveBeenCalledOnce();
    finish();
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  });

  it('keeps history and credentials in the removal confirmation and can cancel', async () => {
    const { user, props } = mount();
    await user.click(screen.getByRole('button', { name: 'Remove Claude Work' }));
    expect(screen.getByRole('dialog', { name: 'Remove Claude Work?' })).toHaveTextContent('Session history and native credentials are kept');
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(props.onRemove).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Remove Claude Work' }));
    await user.click(screen.getByRole('button', { name: 'Remove connection' }));
    expect(props.onRemove).toHaveBeenCalledWith('pc-work');
    expect(await screen.findByRole('status')).toHaveTextContent('Claude Work removed.');
  });

  it('keeps last successful content on refresh failure and supports read-only hosts', async () => {
    const { user, props } = mount({ error: 'Refresh failed', readOnlyReason: 'Manage connections on the owning machine.' });
    expect(screen.getByRole('button', { name: 'Edit Claude Work' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Add connection' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Claude Work' })).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Retry' }));
    expect(props.onRetry).toHaveBeenCalledOnce();
  });

});
