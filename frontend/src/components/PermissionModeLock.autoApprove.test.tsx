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

async function autoApproveIndicator() {
  return (await screen.findByRole('option', { name: /Auto-approve/i })).querySelector('[data-active]');
}

it('shows the owner default without persisting an override until toggled in the menu', async () => {
  render(<Session />);
  const lock = await screen.findByLabelText('Permission mode: Default + Auto-approve');
  expect(mocks.setAutoApprove).not.toHaveBeenCalled();

  await userEvent.click(lock);
  expect(await screen.findByText('Ocman modes')).toBeInTheDocument();
  expect(screen.getByText('Ocman reviewer')).toBeInTheDocument();
  expect(await autoApproveIndicator()).toHaveAttribute('data-active', 'true');

  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: false, overridden: true });
  await userEvent.click(screen.getByRole('option', { name: /Auto-approve/i }));
  await waitFor(() => expect(screen.getByLabelText('Permission mode: Default')).toBeEnabled());
  expect(mocks.setAutoApprove).toHaveBeenCalledWith('ocm_test', false, { enabled: true, overridden: false });
  expect(mocks.setPermissionRules).not.toHaveBeenCalled();

  await userEvent.click(screen.getByLabelText('Permission mode: Default'));
  expect(await autoApproveIndicator()).toHaveAttribute('data-active', 'false');
});

it('refetches after a successful save even if settings refreshed during it', async () => {
  let finish!: () => void;
  mocks.setAutoApprove.mockReturnValueOnce(new Promise<void>((resolve) => { finish = resolve; }));
  render(<Session />);
  const lock = await screen.findByLabelText('Permission mode: Default + Auto-approve');
  await userEvent.click(lock);
  await userEvent.click(await screen.findByRole('option', { name: /Auto-approve/i }));
  act(() => clearSettingsCache());
  await waitFor(() => expect(mocks.getAutoApprove).toHaveBeenCalledTimes(2));
  expect(screen.getByLabelText('Permission mode: Default + Auto-approve')).toBeDisabled();

  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: false, overridden: true });
  await act(async () => finish());
  expect(mocks.getAutoApprove).toHaveBeenCalledTimes(3);
  expect(await screen.findByLabelText('Permission mode: Default')).toBeEnabled();
});

it('explains why an older owner cannot accept a checked write', async () => {
  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: true, overridden: true, readOnlyReason: 'Update the session owner.' });
  render(<Session />);
  await userEvent.click(await screen.findByLabelText('Permission mode: Default + Auto-approve'));
  expect(await screen.findByText('Update the session owner.')).toBeVisible();
  expect(await autoApproveIndicator()).toHaveAttribute('data-active', 'true');
  await userEvent.click(screen.getByRole('option', { name: /Auto-approve/i }));
  expect(mocks.setAutoApprove).not.toHaveBeenCalled();
});

it('keeps the acknowledged setting visible and retries when the confirmation read fails', async () => {
  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: false, overridden: false });
  render(<Session />);
  await userEvent.click(await screen.findByLabelText('Permission mode: Default'));
  mocks.getAutoApprove.mockRejectedValueOnce(new Error('offline'));
  await userEvent.click(await screen.findByRole('option', { name: /Auto-approve/i }));

  const lock = await screen.findByLabelText('Permission mode: Default + Auto-approve');
  await userEvent.click(lock);
  expect(await screen.findByText('Could not refresh auto-approve. Select to retry.')).toBeVisible();
  expect(await autoApproveIndicator()).toHaveAttribute('data-active', 'true');

  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: true, overridden: true });
  await userEvent.click(screen.getByRole('option', { name: /Auto-approve/i }));
  await waitFor(() => expect(mocks.getAutoApprove).toHaveBeenCalledTimes(3));
  expect(mocks.setAutoApprove).toHaveBeenCalledTimes(1);
});

it('retries a failed initial owner read without writing an override', async () => {
  mocks.getAutoApprove.mockRejectedValueOnce(new Error('offline'));
  render(<Session />);
  await userEvent.click(await screen.findByLabelText('Permission mode: Default'));
  expect(await screen.findByText('Could not refresh auto-approve. Select to retry.')).toBeVisible();
  await userEvent.click(screen.getByRole('option', { name: /Auto-approve/i }));
  expect(await screen.findByLabelText('Permission mode: Default + Auto-approve')).toBeEnabled();
  expect(mocks.setAutoApprove).not.toHaveBeenCalled();
});

it('surfaces toggle errors in the lock alert without losing the previous mode', async () => {
  mocks.setAutoApprove.mockRejectedValueOnce(new Error('owner offline'));
  render(<Session />);
  await userEvent.click(await screen.findByLabelText('Permission mode: Default + Auto-approve'));
  await userEvent.click(await screen.findByRole('option', { name: /Auto-approve/i }));
  expect(await screen.findByRole('alert')).toHaveTextContent('owner offline');
});

it('keeps the active session ready when a previous session saves', async () => {
  let finish!: () => void;
  mocks.setAutoApprove.mockReturnValueOnce(new Promise<void>((resolve) => { finish = resolve; }));
  const { rerender } = render(<Session id="a" />);
  await userEvent.click(await screen.findByLabelText('Permission mode: Default + Auto-approve'));
  await userEvent.click(await screen.findByRole('option', { name: /Auto-approve/i }));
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
  expect(await autoApproveIndicator()).toHaveAttribute('data-active', 'false');

  mocks.getAutoApprove.mockResolvedValueOnce({ enabled: true, overridden: true });
  await userEvent.click(screen.getByRole('option', { name: /Auto-approve/i }));
  expect(await screen.findByLabelText('Auto-approve: on')).toBeInTheDocument();
});
