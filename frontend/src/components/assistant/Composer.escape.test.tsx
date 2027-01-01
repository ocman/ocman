// @vitest-environment jsdom
import { createEvent, fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, expect, it, vi } from 'vitest';
import { useRef, useState } from 'react';
import { Popover } from '../Popover';
import { Composer } from './Composer';

beforeEach(() => {
  Element.prototype.scrollIntoView = vi.fn();
});

function press(at: number, init: KeyboardEventInit = {}) {
  const event = createEvent.keyDown(document.body, { key: 'Escape', ...init });
  Object.defineProperty(event, 'timeStamp', { value: at });
  fireEvent(document.body, event);
}

it('stops the turn on a second Escape within 700ms', () => {
  const abort = vi.fn();
  render(<Composer isRunning onAbort={abort} />);
  press(1000);
  expect(abort).not.toHaveBeenCalled();
  press(1700);
  expect(abort).toHaveBeenCalledTimes(1);
  // A third press starts over.
  press(1800);
  expect(abort).toHaveBeenCalledTimes(1);
});

it('names the double Escape in the Stop button title', () => {
  render(<Composer isRunning onAbort={vi.fn()} />);
  expect(screen.getAllByTitle('Stop generation (Esc twice)').length).toBeGreaterThan(0);
  expect(screen.queryByText('Esc to interrupt')).not.toBeInTheDocument();
});

it('keeps the first press when streaming rerenders the composer', () => {
  const abort = vi.fn();
  const { rerender } = render(<Composer isRunning onAbort={() => abort()} />);
  press(1000);
  rerender(<Composer isRunning onAbort={() => abort()} />);
  press(1300);
  expect(abort).toHaveBeenCalledTimes(1);
});

it('does not stop on slow presses, a held key or a key in between', () => {
  const abort = vi.fn();
  render(<Composer isRunning onAbort={abort} />);
  press(1000);
  press(1701);
  press(1750, { repeat: true });
  press(3000);
  press(3100, { key: 'a' });
  press(3200);
  expect(abort).not.toHaveBeenCalled();
});

it.each([false, true])('does not count the Escape that closes the model picker (composer rerendered: %s)', async (rerendered) => {
  const user = userEvent.setup();
  const abort = vi.fn();
  const composer = () => <Composer isRunning onAbort={() => abort()} models={['openai/gpt']} selectedModel="openai/gpt" />;
  const { rerender } = render(composer());
  await user.click(screen.getByTitle('Model (click to change)'));
  await screen.findByRole('combobox');
  // A rerender moves the composer's listener behind the dialog's.
  if (rerendered) rerender(composer());
  await user.keyboard('{Escape}');
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  await user.keyboard('{Escape}');
  expect(abort).not.toHaveBeenCalled();
  await user.keyboard('{Escape}');
  expect(abort).toHaveBeenCalledTimes(1);
});

it('forgets an earlier Escape when a popover swallows the next one', () => {
  const abort = vi.fn();
  function Page() {
    const [open, setOpen] = useState(false);
    const trigger = useRef<HTMLButtonElement>(null);
    return <>
      <Composer isRunning onAbort={abort} />
      <button ref={trigger} onClick={() => setOpen(true)}>Tasks</button>
      <Popover open={open} onClose={() => setOpen(false)} triggerRef={trigger} id="tasks" label="Tasks">Body</Popover>
    </>;
  }
  render(<Page />);
  press(1000);
  fireEvent.click(screen.getByRole('button', { name: 'Tasks' }));
  press(1200);
  expect(screen.queryByText('Body')).not.toBeInTheDocument();
  press(1400);
  expect(abort).not.toHaveBeenCalled();
  press(1500);
  expect(abort).toHaveBeenCalledTimes(1);
});

it('does not count an Escape while a phone panel covers the conversation', () => {
  const abort = vi.fn();
  const page = (covered: boolean) => <div inert={covered}><Composer isRunning onAbort={abort} /></div>;
  const { rerender } = render(page(true));
  press(1000);
  rerender(page(false));
  press(1200);
  expect(abort).not.toHaveBeenCalled();
  press(1400);
  expect(abort).toHaveBeenCalledTimes(1);
});
