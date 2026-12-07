// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { InlineAlert } from './InlineAlert';

it('blocks duplicate retries while busy and re-enables after the parent settles', async () => {
  const user = userEvent.setup();
  const retry = vi.fn();
  const { rerender } = render(<InlineAlert onRetry={retry} retrying>Request failed.</InlineAlert>);
  const button = screen.getByRole('button', { name: 'Retry' });
  expect(button).toBeDisabled();
  expect(button).toHaveAttribute('aria-busy', 'true');
  await user.click(button);
  expect(retry).not.toHaveBeenCalled();
  rerender(<InlineAlert onRetry={retry}>Request failed again.</InlineAlert>);
  expect(button).toBeEnabled();
  expect(button).toHaveAttribute('aria-busy', 'false');
  await user.click(button);
  expect(retry).toHaveBeenCalledOnce();
});
