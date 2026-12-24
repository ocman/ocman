// @vitest-environment jsdom
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { flushPromises, makeSession, makeSessionDetail, renderSessionPage } from './harness';

vi.mock('../NewConversation', () => ({ NewConversation: () => <div data-testid="new-conversation" /> }));
vi.mock('../../../components/TerminalPane', () => ({
  TerminalPane: ({ window, remoteId }: { window: string; remoteId?: string }) => <div data-testid="terminal-pane">{window}@{remoteId}</div>,
}));

function terminalApi() {
  let finishCreate!: (value: { window: string }) => void;
  return {
    finishCreate: (window: string) => finishCreate({ window }),
    term: {
      listWindows: vi.fn(async (_dir: string, remoteId?: string) => ({
        windows: remoteId === 'm2' ? [{ name: 'ocman-x-7', title: 'm2 shell' }] : [],
      })),
      createWindow: vi.fn(() => new Promise<{ window: string }>((resolve) => { finishCreate = resolve; })),
      killWindow: vi.fn(),
    },
  };
}

it('does not resolve an unsubmitted draft through the session sidebar endpoint', async () => {
  const id = 'ocm_01234567-89ab-4cde-8fab-0123456789ab';
  const page = renderSessionPage({ sessionId: `${id}?dir=%2Frepo&draftId=${id}`, sessions: [] });
  expect(await screen.findByTestId('new-conversation')).toBeInTheDocument();
  await waitFor(() => expect(page.store.getSessions).toHaveBeenCalled());
  await act(async () => flushPromises());
  expect(page.store.getSession.mock.calls.filter(([sid]) => sid === id)).toEqual([]);
});

it('drops a pending terminal from the previous machine after a machine switch', async () => {
  const api = terminalApi();
  const page = renderSessionPage({ tmuxAvailable: true, apiOverrides: { term: api.term } as never });
  await act(async () => page.navigate('/session/new?dir=%2Frepo&remoteId=m1'));
  fireEvent.click(await screen.findByRole('button', { name: 'New terminal' }));
  expect(api.term.createWindow).toHaveBeenCalledWith('/repo', 'm1');
  // Same path on both machines: the stale name would address an m2 shell.
  await act(async () => page.navigate('/session/new?dir=%2Frepo&remoteId=m2'));
  expect(await screen.findByRole('tab', { name: /m2 shell/ })).toBeInTheDocument();
  // The dock and NewConversation are siblings; colliding keys duplicate the thread.
  expect(screen.getAllByTestId('new-conversation')).toHaveLength(1);
  await act(async () => api.finishCreate('ocman-x-1'));
  const terminals = within(screen.getByRole('tablist', { name: 'Terminals' }));
  expect(terminals.getAllByRole('tab').map((tab) => tab.textContent)).toEqual(['m2 shell']);
  expect(screen.queryByTestId('terminal-pane')).not.toBeInTheDocument();
});

it('remembers each prepared draft dock separately in the same directory', async () => {
  const first = 'ocm_01234567-89ab-4cde-8fab-0123456789ab';
  const second = 'ocm_12345678-9abc-4def-8abc-123456789abc';
  const draftRoute = (id: string) => `${id}?dir=%2Frepo&draftId=${id}`;
  const term = {
    listWindows: vi.fn().mockResolvedValue({ windows: [{ name: 'shell', title: 'Shell' }] }),
    createWindow: vi.fn(),
    killWindow: vi.fn(),
  };
  const page = renderSessionPage({ sessionId: draftRoute(first), sessions: [], tmuxAvailable: true, apiOverrides: { term } });

  fireEvent.click(await screen.findByRole('tab', { name: 'Shell' }));
  expect(await screen.findByTestId('terminal-pane')).toBeInTheDocument();

  await act(async () => page.navigate(`/session/${draftRoute(second)}`));
  await screen.findByRole('tab', { name: 'Shell' });
  expect(screen.getByRole('button', { name: 'Terminal' })).toHaveAttribute('aria-expanded', 'false');

  await act(async () => page.navigate(`/session/${draftRoute(first)}`));
  expect(await screen.findByTestId('terminal-pane')).toBeInTheDocument();
  expect(term.createWindow).not.toHaveBeenCalled();
});

it('restores terminal visibility separately for sessions sharing a directory', async () => {
  const first = makeSession({ id: 'sess_terminal_first', directory: '/repo' });
  const second = makeSession({ id: 'sess_terminal_second', directory: '/repo' });
  const term = {
    listWindows: vi.fn().mockResolvedValue({ windows: [{ name: 'shell', title: 'Shell' }] }),
    createWindow: vi.fn(),
    killWindow: vi.fn(),
  };
  const page = renderSessionPage({
    sessionId: first.id,
    detail: makeSessionDetail(first),
    sessions: [first, second],
    tmuxAvailable: true,
    apiOverrides: { term },
    storeOverrides: { getSession: vi.fn(async (id: string) => makeSessionDetail(id === first.id ? first : second)) },
  });
  const switchTo = async (id: string) => {
    await act(async () => page.navigate(`/session/${id}`));
    await screen.findByRole('button', { name: 'Terminal' });
  };

  fireEvent.click(await screen.findByRole('tab', { name: 'Shell' }));
  expect(await screen.findByTestId('terminal-pane')).toHaveTextContent('shell@');
  await switchTo(second.id);
  expect(screen.getByRole('button', { name: 'Terminal' })).toHaveAttribute('aria-expanded', 'false');
  let finishDiscovery!: (value: { windows: { name: string; title: string }[] }) => void;
  term.listWindows.mockReturnValueOnce(new Promise((resolve) => { finishDiscovery = resolve; }));
  await switchTo(first.id);
  expect(screen.getByRole('button', { name: 'Terminal' })).toHaveAttribute('aria-expanded', 'false');
  await act(async () => finishDiscovery({ windows: [{ name: 'shell', title: 'Shell' }] }));
  expect(await screen.findByTestId('terminal-pane')).toHaveTextContent('shell@');
  expect(term.createWindow).not.toHaveBeenCalled();

  fireEvent.click(screen.getByRole('button', { name: 'Terminal' }));
  await switchTo(second.id);
  await switchTo(first.id);
  expect(screen.getByRole('button', { name: 'Terminal' })).toHaveAttribute('aria-expanded', 'false');

  fireEvent.click(await screen.findByRole('tab', { name: 'Shell' }));
  await switchTo(second.id);
  term.listWindows.mockResolvedValue({ windows: [] });
  await switchTo(first.id);
  await waitFor(() => expect(screen.getByRole('button', { name: 'Terminal' })).toHaveAttribute('aria-expanded', 'false'));
  expect(term.createWindow).not.toHaveBeenCalled();

  await switchTo(second.id);
  term.listWindows.mockResolvedValue({ windows: [{ name: 'replacement', title: 'Replacement shell' }] });
  await switchTo(first.id);
  await screen.findByRole('tab', { name: 'Replacement shell' });
  expect(screen.getByRole('button', { name: 'Terminal' })).toHaveAttribute('aria-expanded', 'false');
  expect(term.createWindow).not.toHaveBeenCalled();
});
