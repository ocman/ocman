// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { RefreshButton } from './RefreshButton';

it('blocks repeat refreshes while busy and re-enables when the request settles', async () => {
  const user = userEvent.setup();
  const onClick = vi.fn();
  const { rerender } = render(<RefreshButton onClick={onClick} />);
  const button = screen.getByRole('button', { name: 'Refresh' });
  expect(button).toHaveAttribute('aria-busy', 'false');
  await user.click(button);
  expect(onClick).toHaveBeenCalledOnce();
  rerender(<RefreshButton onClick={onClick} loading />);
  expect(button).toBeDisabled();
  expect(button).toHaveAttribute('aria-busy', 'true');
  await user.click(button);
  expect(onClick).toHaveBeenCalledOnce();
  rerender(<RefreshButton onClick={onClick} />);
  await user.click(button);
  expect(onClick).toHaveBeenCalledTimes(2);
});

it.each([false, true])('keeps externally disabled refreshes disabled when loading=%s', async (loading) => {
  const user = userEvent.setup();
  const onClick = vi.fn();
  render(<RefreshButton label="Refresh sessions" title="Reload sessions" size="small" variant="default" disabled loading={loading} onClick={onClick} />);
  const button = screen.getByRole('button', { name: 'Refresh sessions' });
  expect(button).toBeDisabled();
  expect(button).toHaveAttribute('title', 'Reload sessions');
  expect(button).toHaveClass('oc-button--small', 'oc-button--default');
  await user.click(button);
  expect(onClick).not.toHaveBeenCalled();
});
