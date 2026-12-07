// @vitest-environment jsdom
import { useState } from 'react';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { TimeRangeControl } from './TimeRangeControl';

it('changes numeric values with arrow keys and does not deselect the active option', async () => {
  const user = userEvent.setup();
  const onChange = vi.fn();
  function Filter() {
    const [value, setValue] = useState(168);
    return <TimeRangeControl value={value} onChange={(next) => { onChange(next); setValue(next); }} />;
  }
  render(<Filter />);
  const group = screen.getByRole('radiogroup', { name: 'Time range' });
  const selected = within(group).getByRole('radio', { name: '7d' });
  await user.tab();
  expect(selected).toHaveFocus();
  await user.keyboard('{ArrowRight}');
  expect(within(group).getByRole('radio', { name: '30d' })).toBeChecked();
  expect(onChange).toHaveBeenLastCalledWith(720);
  await user.keyboard('{ArrowRight}');
  const all = within(group).getByRole('radio', { name: 'All' });
  expect(all).toBeChecked();
  expect(onChange).toHaveBeenLastCalledWith(0);
  onChange.mockClear();
  await user.click(all);
  expect(all).toBeChecked();
  expect(onChange).not.toHaveBeenCalled();
});

