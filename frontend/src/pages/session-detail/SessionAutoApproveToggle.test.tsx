// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { useAutoApprove } from '../../lib/useAutoApprove';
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
  fireEvent.click(toggle);
  await waitFor(() => expect(toggle).toHaveAttribute('aria-pressed', 'false'));
  expect(api.setAutoApprove).toHaveBeenCalledWith('ocm_test', false, { enabled: true, overridden: false });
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
