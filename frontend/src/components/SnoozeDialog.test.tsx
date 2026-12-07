// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { SnoozeDialog } from './SnoozeDialog';

afterEach(() => vi.useRealTimers());

it('disables inputs and dismissal while a request is pending', async () => {
  const onClose = vi.fn();
  const onSnooze = vi.fn();
  const { rerender } = render(<SnoozeDialog busy={false} error="" onClose={onClose} onSnooze={onSnooze} />);
  fireEvent.change(screen.getByLabelText('Wake-up date'), { target: { value: '2099-01-02' } });
  rerender(<SnoozeDialog busy error="" onClose={onClose} onSnooze={onSnooze} />);
  expect(screen.getByLabelText('Wake-up date')).toBeDisabled();
  expect(screen.getByLabelText('Wake-up time')).toBeDisabled();
  const submit = screen.getByRole('button', { name: 'Snoozing...' });
  expect(submit).toBeDisabled();
  fireEvent.submit(submit.closest('form')!);
  await userEvent.keyboard('{Escape}');
  expect(onSnooze).not.toHaveBeenCalled();
  expect(onClose).not.toHaveBeenCalled();
});
