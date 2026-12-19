// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { useAutoApprove } from '../../lib/useAutoApprove';
import { SessionAutoApproveToggle } from './SessionAutoApproveToggle';

const api = vi.hoisted(() => ({
  getAutoApprove: vi.fn().mockResolvedValue({ enabled: true, overridden: false }),
  setAutoApprove: vi.fn().mockResolvedValue(undefined),
}));
vi.mock('../../lib/api', () => ({ api }));

function Session() {
  const autoApprove = useAutoApprove({ sessionId: 'ocm_test', capable: true });
  return <SessionAutoApproveToggle autoApprove={autoApprove} />;
}

it('shows the owner default without persisting an override until clicked', async () => {
  render(<Session />);
  const toggle = screen.getByRole('button', { name: 'Auto-approve' });
  await waitFor(() => expect(toggle).toHaveAttribute('aria-pressed', 'true'));
  expect(api.setAutoApprove).not.toHaveBeenCalled();
  fireEvent.click(toggle);
  await waitFor(() => expect(toggle).toHaveAttribute('aria-pressed', 'false'));
  expect(api.setAutoApprove).toHaveBeenCalledWith('ocm_test', false);
});
