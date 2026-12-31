// @vitest-environment jsdom
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';
import type { ConnectionPlatform } from '../lib/platformConnections';
import { ConfirmProvider } from './ConfirmDialog';
import { PlatformConnectionDialog } from './PlatformConnectionDialog';

const platforms: ConnectionPlatform[] = [
  { id: 'codex', label: 'Codex', existingDirectory: '/existing', supportsIsolation: true, supportsSpecific: true, isolationNote: 'Separate configuration' },
  { id: 'claudecode', label: 'Claude Code', existingDirectory: '/other', supportsIsolation: true, isolationNote: 'Separate configuration' },
];
const checked = { status: 'ready' as const, reservationId: 'stp_original', directory: '/owner/reserved/config', checks: [] };
const input = { kind: 'codex', name: 'Work', configuration: 'existing', directory: '', enabled: true };

function mount(onCheck = vi.fn().mockResolvedValue(checked), onSave = vi.fn().mockResolvedValue(undefined)) {
  render(<MemoryRouter><ConfirmProvider><PlatformConnectionDialog platforms={platforms} connections={[]} onCheck={onCheck} onSave={onSave} onClose={vi.fn()} /></ConfirmProvider></MemoryRouter>);
  return { user: userEvent.setup(), onCheck, onSave };
}

async function checkInitial(user: ReturnType<typeof userEvent.setup>) {
  await user.type(screen.getByRole('textbox', { name: 'Name' }), 'Work');
  await user.click(screen.getByRole('combobox', { name: 'Platform' }));
  await user.click(screen.getByRole('option', { name: 'Codex' }));
  await user.click(screen.getByRole('button', { name: 'Check setup' }));
  expect(await screen.findByText(checked.directory)).toBeVisible();
}

describe('platform setup receipts', () => {
  it('requires a specific folder and drops the previous reservation when the folder changes', async () => {
    const { user, onCheck } = mount();
    await user.click(screen.getByRole('combobox', { name: 'Platform' }));
    await user.click(screen.getByRole('option', { name: 'Codex' }));
    await user.selectOptions(screen.getByRole('combobox', { name: 'Configuration' }), 'specific');
    const submit = () => screen.getByRole('button', { name: 'Check setup' });
    expect(submit()).toBeDisabled();
    await user.type(screen.getByRole('textbox', { name: 'Configuration folder' }), '/accounts/work');
    await user.click(submit());
    expect(onCheck).toHaveBeenCalledWith({ ...input, name: 'Codex', configuration: 'specific', directory: '/accounts/work' });
    await user.click(screen.getByRole('button', { name: 'Back' }));
    await user.type(screen.getByRole('textbox', { name: 'Configuration folder' }), '-2');
    await user.click(submit());
    expect(onCheck.mock.calls[1][0]).not.toHaveProperty('reservationId');
  });

  it('drops a recovered receipt when configuration changes', async () => {
    const onCheck = vi.fn().mockResolvedValue({ ...checked, reservationId: 'stp_new' });
    render(<MemoryRouter><ConfirmProvider><PlatformConnectionDialog platforms={platforms} connections={[]} recoveredInput={{ ...input, configuration: 'existing', reservationId: 'stp_old' }} onCheck={onCheck} onSave={vi.fn()} onClose={vi.fn()} /></ConfirmProvider></MemoryRouter>);
    const user = userEvent.setup();
    await user.selectOptions(screen.getByRole('combobox', { name: 'Configuration' }), 'isolated');
    await user.click(screen.getByRole('button', { name: 'Check setup' }));
    expect(onCheck).toHaveBeenCalledWith({ ...input, configuration: 'isolated' });
  });

  it.each(['kind', 'configuration'])('starts a new setup only when the %s changes', async field => {
    const replacement = { ...checked, reservationId: 'stp_replacement' };
    const onCheck = vi.fn().mockResolvedValueOnce(checked).mockResolvedValue(replacement);
    const { user, onSave } = mount(onCheck);
    await checkInitial(user);
    await user.click(screen.getByRole('button', { name: 'Back' }));
    if (field === 'kind') {
      await user.click(screen.getByRole('combobox', { name: 'Platform' }));
      await user.click(screen.getByRole('option', { name: 'Claude Code' }));
    }
    if (field === 'configuration') await user.selectOptions(screen.getByRole('combobox', { name: 'Configuration' }), 'isolated');
    await user.click(screen.getByRole('button', { name: 'Check setup' }));
    expect(onCheck.mock.calls[1][0]).not.toHaveProperty('reservationId');
    await user.click(screen.getByRole('button', { name: 'Add connection' }));
    expect(onSave.mock.calls[0][0]).toHaveProperty('reservationId', replacement.reservationId);
  });

  it.each(['stp_another_account', undefined])('refuses an owner response that changes or drops the receipt: %s', async reservationId => {
    const onCheck = vi.fn().mockResolvedValueOnce(checked).mockResolvedValueOnce({ ...checked, reservationId }).mockResolvedValue(checked);
    const { user, onSave } = mount(onCheck);
    await checkInitial(user);
    await user.click(screen.getByRole('button', { name: 'Check again' }));
    expect(await screen.findByText(/The setup reservation changed/)).toBeVisible();
    expect(within(screen.getByRole('dialog')).queryByRole('button', { name: 'Add connection' })).not.toBeInTheDocument();
    expect(onSave).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Check setup' }));
    expect(onCheck).toHaveBeenNthCalledWith(3, { ...input, reservationId: checked.reservationId });
    expect(await screen.findByText(checked.directory)).toBeVisible();
  });

});
