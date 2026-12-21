// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { SnoozeDialog } from './SnoozeDialog';

afterEach(() => vi.useRealTimers());

it.each([
  [new Date(2026, 9, 12, 12, 29), '2026-10-12', '16:00'],
  [new Date(2026, 9, 12, 19, 30), '2026-10-13', '00:00'],
])('prefills the rounded wake-up date and time when opened at %s', (now, date, time) => {
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.setSystemTime(now);
  const onSnooze = vi.fn();
  render(<SnoozeDialog busy={false} error="" prefill onClose={vi.fn()} onSnooze={onSnooze} />);

  expect(screen.getByLabelText('Wake-up date')).toHaveValue(date);
  expect(screen.getByLabelText('Wake-up time')).toHaveValue(time);
  expect(onSnooze).not.toHaveBeenCalled();
  const submit = screen.getByRole('button', { name: 'Snooze' });
  expect(submit).toBeEnabled();
  fireEvent.click(submit);
  expect(onSnooze).toHaveBeenCalledWith(new Date(`${date}T${time}`).getTime());
});

it('disables inputs and dismissal while a request is pending', async () => {
  const onClose = vi.fn();
  const onSnooze = vi.fn();
  const { rerender } = render(<SnoozeDialog busy={false} error="" prefill onClose={onClose} onSnooze={onSnooze} />);
  fireEvent.change(screen.getByLabelText('Wake-up date'), { target: { value: '2099-01-02' } });
  rerender(<SnoozeDialog busy error="" prefill onClose={onClose} onSnooze={onSnooze} />);
  expect(screen.getByLabelText('Wake-up date')).toBeDisabled();
  expect(screen.getByLabelText('Wake-up time')).toBeDisabled();
  const submit = screen.getByRole('button', { name: 'Snoozing...' });
  expect(submit).toBeDisabled();
  fireEvent.submit(submit.closest('form')!);
  await userEvent.keyboard('{Escape}');
  expect(onSnooze).not.toHaveBeenCalled();
  expect(onClose).not.toHaveBeenCalled();
});
