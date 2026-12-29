// @vitest-environment jsdom
import { act, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, expect, it, vi } from 'vitest';
import { useAutoApprove } from '../lib/useAutoApprove';
import { clearSettingsCache } from '../lib/projectSettingsCache';
import { PermissionModeLock } from './PermissionModeLock';

const mocks = vi.hoisted(() => ({
  getPermissionRules: vi.fn(),
  setPermissionRules: vi.fn(),
  getAutoApprove: vi.fn(),
  setAutoApprove: vi.fn(),
}));
vi.mock('../lib/api', () => ({ api: mocks }));

beforeEach(() => {
  vi.clearAllMocks();
  Element.prototype.scrollIntoView = vi.fn();
  mocks.getPermissionRules.mockResolvedValue({ rules: [] });
  mocks.setPermissionRules.mockResolvedValue(undefined);
  mocks.getAutoApprove.mockResolvedValue({ enabled: true, overridden: false });
  mocks.setAutoApprove.mockResolvedValue(undefined);
});

function Session({ id = 'ocm_test', permissionRules = true }: { id?: string; permissionRules?: boolean }) {
  const autoApprove = useAutoApprove({ sessionId: id, capable: true });
  return <PermissionModeLock sessionId={id} permissionRules={permissionRules} autoApprove={autoApprove} />;
}

async function autoApproveOption(state?: 'On' | 'Off' | 'Unavailable' | 'Loading') {
  const pattern = state ? new RegExp(`Auto-approve: ${state}`, 'i') : /Auto-approve/i;
  return screen.findByRole('option', { name: pattern });
}

it('shows the owner default and exposes on/off state in the option name independently of highlight', async () => {
  render(<Session />);
  const lock = await screen.findByLabelText('Permission mode: Default + Auto-approve');
  expect(mocks.setAutoApprove).not.toHaveBeenCalled();

  await userEvent.click(lock);
  expect(await screen.findByText('Ocman modes')).toBeInTheDocument();
  expect(screen.getByText('Ocman reviewer')).toBeInTheDocument();

  // Default option is highlighted (aria-selected="true"), while Auto-approve is not highlighted yet still exposes "On".
  const onOption = await autoApproveOption('On');
  expect(onOption).toHaveAttribute('aria-selected', 'false');
  expect(onOption.querySelector('[data-active]')).toHaveAttribute('data-active', 'true');

  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: false, overridden: true });
  await userEvent.click(onOption);
  await waitFor(() => expect(screen.getByLabelText('Permission mode: Default')).toBeEnabled());
  expect(mocks.setAutoApprove).toHaveBeenCalledWith('ocm_test', false, { enabled: true, overridden: false });
  expect(mocks.setPermissionRules).not.toHaveBeenCalled();

  await userEvent.click(screen.getByLabelText('Permission mode: Default'));
  const offOption = await autoApproveOption('Off');
  expect(offOption).toHaveAttribute('aria-selected', 'false');
  expect(offOption.querySelector('[data-active]')).toHaveAttribute('data-active', 'false');
});

it('shows a saving status and refetches after a successful save even if settings refreshed during it', async () => {
  let finish!: () => void;
  mocks.setAutoApprove.mockReturnValueOnce(new Promise<void>((resolve) => { finish = resolve; }));
  render(<Session />);
  const lock = await screen.findByLabelText('Permission mode: Default + Auto-approve');
  await userEvent.click(lock);
  await userEvent.click(await autoApproveOption('On'));

  expect(screen.getByRole('status')).toHaveTextContent('Saving…');
  expect(screen.getByLabelText('Permission mode: Default + Auto-approve')).toBeDisabled();

  act(() => clearSettingsCache());
  await waitFor(() => expect(mocks.getAutoApprove).toHaveBeenCalledTimes(2));

  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: false, overridden: true });
  await act(async () => finish());
  expect(mocks.getAutoApprove).toHaveBeenCalledTimes(3);
  expect(screen.queryByRole('status')).not.toBeInTheDocument();
  expect(await screen.findByLabelText('Permission mode: Default')).toBeEnabled();
});

it('explains why an older owner cannot accept a checked write', async () => {
  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: true, overridden: true, readOnlyReason: 'Update the session owner.' });
  render(<Session />);
  await userEvent.click(await screen.findByLabelText('Permission mode: Default + Auto-approve'));
  expect(await screen.findByText('Update the session owner.')).toBeVisible();
  const onOption = await autoApproveOption('On');
  expect(onOption.querySelector('[data-active]')).toHaveAttribute('data-active', 'true');
  await userEvent.click(onOption);
  expect(mocks.setAutoApprove).not.toHaveBeenCalled();
});

it('keeps the acknowledged setting visible and exposes a visible retry when the confirmation read fails', async () => {
  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: false, overridden: false });
  render(<Session />);
  await userEvent.click(await screen.findByLabelText('Permission mode: Default'));
  mocks.getAutoApprove.mockRejectedValueOnce(new Error('offline'));
  await userEvent.click(await autoApproveOption('Off'));

  expect(await screen.findByLabelText('Permission mode: Default + Auto-approve')).toBeInTheDocument();
  const retryButton = await screen.findByRole('button', { name: 'Retry auto-approve' });
  expect(retryButton).toBeVisible();

  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: true, overridden: true });
  await userEvent.click(retryButton);
  await waitFor(() => expect(mocks.getAutoApprove).toHaveBeenCalledTimes(3));
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Retry auto-approve' })).not.toBeInTheDocument());
  expect(mocks.setAutoApprove).toHaveBeenCalledTimes(1);
});

it('shows an unavailable state and visible retry when the initial owner read fails', async () => {
  mocks.getAutoApprove.mockRejectedValueOnce(new Error('offline'));
  render(<Session permissionRules={false} />);

  // Must not falsely claim "Auto-approve: off" while the owner state is unknown.
  expect(await screen.findByLabelText('Auto-approve: unavailable')).toBeInTheDocument();
  const retryButton = await screen.findByRole('button', { name: 'Retry auto-approve' });
  expect(retryButton).toBeVisible();

  await userEvent.click(screen.getByLabelText('Auto-approve: unavailable'));
  expect(await autoApproveOption('Unavailable')).toBeInTheDocument();
  await userEvent.click(screen.getByRole('option', { name: /Auto-approve: Unavailable/i }));

  expect(await screen.findByLabelText('Auto-approve: on')).toBeEnabled();
  expect(screen.queryByRole('button', { name: 'Retry auto-approve' })).not.toBeInTheDocument();
  expect(mocks.setAutoApprove).not.toHaveBeenCalled();
});

it('surfaces toggle errors in the lock alert without losing the previous mode', async () => {
  mocks.setAutoApprove.mockRejectedValueOnce(new Error('owner offline'));
  render(<Session />);
  await userEvent.click(await screen.findByLabelText('Permission mode: Default + Auto-approve'));
  await userEvent.click(await autoApproveOption('On'));
  expect(await screen.findByRole('alert')).toHaveTextContent('owner offline');
});

it('keeps the active session ready when a previous session saves', async () => {
  let finish!: () => void;
  mocks.setAutoApprove.mockReturnValueOnce(new Promise<void>((resolve) => { finish = resolve; }));
  const { rerender } = render(<Session id="a" />);
  await userEvent.click(await screen.findByLabelText('Permission mode: Default + Auto-approve'));
  await userEvent.click(await autoApproveOption('On'));
  rerender(<Session id="b" />);
  await waitFor(() => expect(mocks.getAutoApprove).toHaveBeenCalledWith('b'));
  await act(async () => finish());
  expect(await screen.findByLabelText('Permission mode: Default + Auto-approve')).toBeEnabled();
});

it('renders auto-approve in the menu even when permission rules are unavailable', async () => {
  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: false, overridden: false });
  render(<Session permissionRules={false} />);
  expect(mocks.getPermissionRules).not.toHaveBeenCalled();
  await userEvent.click(await screen.findByLabelText('Auto-approve: off'));
  expect(screen.queryByText('Ocman modes')).not.toBeInTheDocument();
  const offOption = await autoApproveOption('Off');
  expect(offOption.querySelector('[data-active]')).toHaveAttribute('data-active', 'false');

  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: true, overridden: true });
  await userEvent.click(offOption);
  expect(await screen.findByLabelText('Auto-approve: on')).toBeInTheDocument();
});
