// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { useAutoApprove } from '../../lib/useAutoApprove';
import { clearSettingsCache } from '../../lib/projectSettingsCache';
import { SessionAutoApproveToggle } from './SessionAutoApproveToggle';

const api = vi.hoisted(() => ({
  getAutoApprove: vi.fn().mockResolvedValue({ enabled: true, overridden: false }),
  setAutoApprove: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('../../lib/api', () => ({ api }));

beforeEach(() => vi.clearAllMocks());

function Session({ id = 'ocm_test' }: { id?: string }) {
  const autoApprove = useAutoApprove({ sessionId: id, capable: true });
  return <SessionAutoApproveToggle autoApprove={autoApprove} />;
}

it('shows the owner default without persisting an override until clicked', async () => {
  render(<Session />);
  const toggle = screen.getByRole('button', { name: 'Auto-approve' });
  await waitFor(() => expect(toggle).toHaveAttribute('aria-pressed', 'true'));
  expect(api.setAutoApprove).not.toHaveBeenCalled();
  api.getAutoApprove.mockResolvedValueOnce({ enabled: false, overridden: true });
  fireEvent.click(toggle);
  await waitFor(() => { expect(toggle).toBeEnabled(); expect(toggle).toHaveAttribute('aria-pressed', 'false'); });
  expect(api.setAutoApprove).toHaveBeenCalledWith('ocm_test', false, { enabled: true, overridden: false });
});

it('refetches after a successful save even if settings refreshed during it', async () => {
  let finish!: () => void;
  api.setAutoApprove.mockReturnValueOnce(new Promise<void>((resolve) => { finish = resolve; }));
  render(<Session />);
  const toggle = screen.getByRole('button', { name: 'Auto-approve' });
  await waitFor(() => expect(toggle).toBeEnabled());
  fireEvent.click(toggle);
  act(() => clearSettingsCache());
  await waitFor(() => expect(api.getAutoApprove).toHaveBeenCalledTimes(2));
  expect(toggle).toHaveAttribute('aria-pressed', 'true');
  api.getAutoApprove.mockResolvedValueOnce({ enabled: false, overridden: true });
  await act(async () => finish());
  expect(api.getAutoApprove).toHaveBeenCalledTimes(3);
  expect(toggle).toBeEnabled();
  expect(toggle).toHaveAttribute('aria-pressed', 'false');
});

it('explains why an older owner cannot accept a checked write', async () => {
  api.getAutoApprove.mockResolvedValueOnce({ enabled: true, overridden: true, readOnlyReason: 'Update the session owner.' });
  render(<Session />);
  expect(await screen.findByText('Update the session owner.')).toBeVisible();
  const toggle = screen.getByRole('button', { name: 'Auto-approve' });
  expect(toggle).toBeDisabled();
  expect(toggle).toHaveAttribute('aria-pressed', 'true');
});

it('keeps the acknowledged setting visible when the confirmation read fails', async () => {
  api.getAutoApprove.mockResolvedValueOnce({ enabled: false, overridden: false });
  render(<Session />);
  const toggle = screen.getByRole('button', { name: 'Auto-approve' });
  await waitFor(() => expect(toggle).toBeEnabled());
  api.getAutoApprove.mockRejectedValueOnce(new Error('offline'));
  fireEvent.click(toggle);
  expect(await screen.findByRole('button', { name: 'Retry auto-approve' })).toBeVisible();
  expect(toggle).toHaveAttribute('aria-pressed', 'true');
  expect(toggle).toBeDisabled();
});

it('retries a failed owner read without writing an override', async () => {
  api.getAutoApprove.mockRejectedValueOnce(new Error('offline'));
  render(<Session />);
  fireEvent.click(await screen.findByRole('button', { name: 'Retry auto-approve' }));
  await waitFor(() => expect(screen.getByRole('button', { name: 'Auto-approve' })).toBeEnabled());
  expect(api.setAutoApprove).not.toHaveBeenCalled();
});

it('keeps the active session ready when a previous session saves', async () => {
  let finish!: () => void;
  api.setAutoApprove.mockReturnValueOnce(new Promise<void>((resolve) => { finish = resolve; }));
  const { rerender } = render(<Session id="a" />);
  const toggle = screen.getByRole('button', { name: 'Auto-approve' });
  await waitFor(() => expect(toggle).toBeEnabled());
  fireEvent.click(toggle);
  rerender(<Session id="b" />);
  await waitFor(() => expect(api.getAutoApprove).toHaveBeenCalledWith('b'));
  await act(async () => finish());
  expect(toggle).toBeEnabled();
  expect(toggle).toHaveAttribute('aria-pressed', 'true');
});
