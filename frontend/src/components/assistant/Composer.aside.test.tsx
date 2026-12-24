// @vitest-environment jsdom
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { Composer } from './Composer';

const caps = { agentCatalog: true, asides: true };
vi.mock('../../lib/useCapabilities', async (importOriginal) => ({
  ...await importOriginal<typeof import('../../lib/useCapabilities')>(),
  usePlatformCapabilities: () => caps,
}));

const handlers = { onSend: vi.fn(), onCommand: vi.fn(), onAside: vi.fn() };
beforeEach(() => { caps.asides = true; Object.values(handlers).forEach((handler) => handler.mockReset()); handlers.onAside.mockResolvedValue(1); });
const type = (value: string) => { const input = screen.getByRole('textbox'); fireEvent.input(input, { target: { value } }); return input; };

it('says the main agent will not see a side question and asks it while running', async () => {
  render(<Composer sessionId="aside" isRunning {...handlers} />);
  const input = type('/btw which tests?');
  expect(screen.getByText("Side question. The main agent won't see this")).toBeVisible();
  expect(input).toHaveAccessibleDescription(/main agent won't see this/);
  expect(screen.queryByRole('button', { name: /Queue|Attach|Send/ })).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: 'Ask' }));
  await waitFor(() => expect(input).toHaveValue(''));
  expect(handlers.onAside).toHaveBeenCalledWith({ question: 'which tests?' });
  expect(handlers.onSend).not.toHaveBeenCalled();
  expect(handlers.onCommand).not.toHaveBeenCalled();
  expect(screen.queryByText(/main agent won't see/)).toBeNull();
});

it('names the aside a reply goes to, also with the queue shortcut', async () => {
  render(<Composer sessionId="aside" isRunning {...handlers} />);
  const input = type('/btw @btw-2 and mobile?');
  expect(screen.getByText("Replying to btw-2. The main agent won't see this")).toBeVisible();
  expect(screen.getByRole('button', { name: 'Reply' })).toBeVisible();
  fireEvent.keyDown(input, { key: 'Enter', ctrlKey: true });
  await waitFor(() => expect(handlers.onAside).toHaveBeenCalledWith({ number: 2, question: 'and mobile?' }));
  expect(handlers.onSend).not.toHaveBeenCalled();
});

it('keeps the text and shows why when asking fails', async () => {
  handlers.onAside.mockRejectedValue(new Error('There is no btw-9 in this conversation.'));
  render(<Composer sessionId="aside" isRunning={false} {...handlers} />);
  const input = type('/btw @btw-9 hm');
  fireEvent.keyDown(input, { key: 'Enter' });
  expect(await screen.findByRole('alert')).toHaveTextContent('There is no btw-9 in this conversation.');
  expect(input).toHaveValue('/btw @btw-9 hm');
});

it('refuses an empty question and attachments', async () => {
  render(<Composer sessionId="aside" isRunning={false} {...handlers} initialAttachments={{ images: [{ url: 'data:image/png;base64,abc', mime: 'image/png' }], files: [] }} />);
  type('/btw ');
  fireEvent.click(screen.getByRole('button', { name: 'Ask' }));
  expect(await screen.findByRole('alert')).toHaveTextContent('Enter a side question after /btw.');
  type('/btw why?');
  fireEvent.click(screen.getByRole('button', { name: 'Ask' }));
  expect(await screen.findByRole('alert')).toHaveTextContent(/can't include attachments/);
  expect(handlers.onAside).not.toHaveBeenCalled();
});

it.each(['/btw why?', '/btw\nwhy?', '/btw\twhy?', '/btw'])('refuses %j where the platform cannot guarantee it, and keeps it from the main agent', async (text) => {
  caps.asides = false;
  render(<Composer sessionId="aside" isRunning={false} {...handlers} commands={[{ name: 'btw', description: 'native' }]} />);
  type('/btw');
  expect(screen.queryByRole('option', { name: /btw/ })).toBeNull();
  const input = type(text);
  expect(screen.queryByText(/main agent won't see/)).toBeNull();
  fireEvent.keyDown(input, { key: 'Enter', ctrlKey: true });
  expect(await screen.findByRole('alert')).toHaveTextContent('Side questions are not available on this platform.');
  expect(input).toHaveValue(text);
  Object.values(handlers).forEach((handler) => expect(handler).not.toHaveBeenCalled());
});

it('needs a conversation to ask about', async () => {
  render(<Composer sessionId="aside" isRunning={false} onSend={handlers.onSend} onCommand={handlers.onCommand} />);
  fireEvent.keyDown(type('/btw why?'), { key: 'Enter' });
  expect(await screen.findByRole('alert')).toHaveTextContent('Start the conversation before asking a side question.');
  expect(handlers.onSend).not.toHaveBeenCalled();
  expect(handlers.onCommand).not.toHaveBeenCalled();
});
