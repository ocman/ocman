// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { expect, it, vi } from 'vitest';
import { Composer } from './Composer';

vi.mock('../../lib/useCapabilities', async (importOriginal) => ({
  ...await importOriginal<typeof import('../../lib/useCapabilities')>(),
  usePlatformCapabilities: () => ({ agentCatalog: true }),
}));

const suggestion = { name: 'Use suggested prompt: run the tests' };

it('fills the box with Tab without sending, then gives Tab back to the agent switcher', async () => {
  const user = userEvent.setup();
  const onSend = vi.fn();
  const onAgentChange = vi.fn();
  render(<Composer isRunning={false} suggestedPrompt="run the tests" onSend={onSend} onAgentChange={onAgentChange}
    agents={[{ name: 'build' }, { name: 'plan' }] as never} activeAgent="build" />);
  const input = screen.getByRole('textbox');
  expect(input).toHaveAttribute('placeholder', 'run the tests');
  expect(input).toHaveAttribute('aria-describedby', screen.getByRole('button', suggestion).id);
  await user.click(input);
  await user.keyboard('{Tab}');
  expect(input).toHaveValue('run the tests');
  expect(onSend).not.toHaveBeenCalled();
  expect(onAgentChange).not.toHaveBeenCalled();
  expect(screen.queryByRole('button', suggestion)).not.toBeInTheDocument();
  await user.keyboard('{Tab}');
  expect(onAgentChange).toHaveBeenCalledWith('plan');
  await user.keyboard('{Enter}');
  expect(onSend.mock.calls[0][0]).toBe('run the tests');
});

it('keeps Shift+Tab for agents and offers a button for touch', async () => {
  const user = userEvent.setup();
  const onAgentChange = vi.fn();
  render(<Composer isRunning={false} suggestedPrompt="run the tests" onAgentChange={onAgentChange}
    agents={[{ name: 'build' }, { name: 'plan' }] as never} activeAgent="build" />);
  const input = screen.getByRole('textbox');
  await user.click(input);
  await user.keyboard('{Shift>}{Tab}{/Shift}');
  expect(input).toHaveValue('');
  expect(onAgentChange).toHaveBeenCalledWith('plan');
  await user.click(screen.getByRole('button', suggestion));
  expect(input).toHaveValue('run the tests');
  expect(input).toHaveFocus();
});

it('never sends a suggestion with Enter and hides it once there is text', async () => {
  const user = userEvent.setup();
  const onSend = vi.fn();
  render(<Composer isRunning={false} suggestedPrompt="run the tests" onSend={onSend} />);
  await user.click(screen.getByRole('textbox'));
  await user.keyboard('{Enter}');
  expect(onSend).not.toHaveBeenCalled();
  await user.keyboard('x');
  expect(screen.queryByRole('button', suggestion)).not.toBeInTheDocument();
});

it.each([
  ['a turn is running', { isRunning: true }],
  ['the composer is disabled', { isRunning: false, disabled: true }],
  ['a message is queued', { isRunning: false, queuedMessages: [{ id: 'q', text: 'next', hasImages: false }] }],
])('hides the suggestion while %s', (_, props) => {
  render(<Composer suggestedPrompt="run the tests" {...props} />);
  expect(screen.queryByRole('button', suggestion)).not.toBeInTheDocument();
  expect(screen.getByRole('textbox')).not.toHaveAttribute('placeholder', 'run the tests');
});
