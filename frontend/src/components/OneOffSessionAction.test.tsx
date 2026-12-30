// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { beforeEach, expect, it, vi } from 'vitest';
import { postJSON } from '../lib/api.requests';
import { useShortcutDispatcher, useShortcutRegistry } from '../lib/shortcutRegistry';
import { OneOffSessionAction } from './OneOffSessionAction';

vi.mock('../lib/api.requests', () => ({ fetchJSON: vi.fn(), postJSON: vi.fn() }));
const post = vi.mocked(postJSON);

function Harness({ onNavigate, shortcutOnly }: { onNavigate?: () => void; shortcutOnly?: boolean }) {
  useShortcutDispatcher();
  const location = useLocation();
  return <><OneOffSessionAction onNavigate={onNavigate} shortcutOnly={shortcutOnly} /><output data-testid="route">{location.pathname}{location.search}</output><textarea aria-label="Prompt" /></>;
}

beforeEach(() => { vi.resetAllMocks(); });

it('prevents duplicate allocation while the request is in flight', async () => {
  let resolve!: (value: unknown) => void;
  post.mockImplementation(() => new Promise((done) => { resolve = done; }));
  render(<MemoryRouter><Harness /></MemoryRouter>);
  fireEvent.keyDown(window, { code: 'KeyO', altKey: true });
  fireEvent.keyDown(window, { code: 'KeyO', altKey: true });
  expect(post).toHaveBeenCalledOnce();
  expect(screen.getByRole('button', { name: 'New one-off session' })).toBeDisabled();
  await act(async () => { resolve({ directory: '/tmp/one-off' }); });
});

it('shows allocation failures, then allows retry without navigating on error', async () => {
  post.mockRejectedValueOnce(new Error('Machine is disconnected')).mockResolvedValueOnce({ directory: '/tmp/retry' });
  const { container } = render(<MemoryRouter><Harness /></MemoryRouter>);
  fireEvent.click(screen.getByRole('button', { name: 'New one-off session' }));
  expect(await screen.findByRole('alert')).toHaveTextContent('Machine is disconnected');
  expect(container).not.toContainElement(screen.getByRole('dialog'));
  expect(screen.getByTestId('route')).toHaveTextContent('/');
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  expect(post).toHaveBeenCalledTimes(2);
});

it('allows cancelling an allocation error', async () => {
  post.mockRejectedValue('Allocation failed');
  render(<MemoryRouter><Harness /></MemoryRouter>);
  fireEvent.click(screen.getByRole('button', { name: 'New one-off session' }));
  expect(await screen.findByRole('alert')).toHaveTextContent('Allocation failed');
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
});

it('supports a phone action without registering a second global shortcut', async () => {
  post.mockResolvedValue({ directory: '/tmp/phone' });
  const onNavigate = vi.fn();
  render(<MemoryRouter><OneOffSessionAction registerShortcut={false} onNavigate={onNavigate} /></MemoryRouter>);
  expect(useShortcutRegistry.getState().shortcuts.has('site.one-off-session')).toBe(false);
  fireEvent.click(screen.getByRole('button', { name: 'New one-off session' }));
  await waitFor(() => expect(onNavigate).toHaveBeenCalledOnce());
});
