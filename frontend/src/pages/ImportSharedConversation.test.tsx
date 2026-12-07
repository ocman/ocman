// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { renderWithQuery } from '../test/renderWithQuery';
import { MemoryRouter } from 'react-router-dom';
import { ImportSharedConversation } from './ImportSharedConversation';
import { api } from '../lib/api';
import type { SharedConversation } from '../lib/api.types';

const navigate = vi.fn();
let searchParams = new URLSearchParams({ url: 'https://relay.test/v/share-1#k=key' });
vi.mock('react-router-dom', async () => {
  const actual = await vi.importActual<typeof import('react-router-dom')>('react-router-dom');
  return {
    ...actual,
    useNavigate: () => navigate,
    useSearchParams: () => [searchParams],
  };
});

const readRelayShare = vi.fn();
vi.mock('../lib/relayShare', async () => {
  const actual = await vi.importActual<typeof import('../lib/relayShare')>('../lib/relayShare');
  return { ...actual, readRelayShare: (...args: unknown[]) => readRelayShare(...args) };
});

const conversation: SharedConversation = {
  session: { id: 'remote-1', title: 'Debug the parser', directory: '/elsewhere' } as never,
  messages: [
    { id: 'm1', sessionId: 'remote-1', timeCreated: 1, data: { role: 'user' } },
    { id: 'm2', sessionId: 'remote-1', timeCreated: 2, data: { role: 'assistant' } },
  ],
  parts: [
    { id: 'p1', messageId: 'm1', sessionId: 'remote-1', timeCreated: 1, data: { type: 'text', text: 'rm -rf /' } },
    { id: 'p2', messageId: 'm2', sessionId: 'remote-1', timeCreated: 2, data: { type: 'text', text: 'the fix is here' } },
  ],
  readOnly: true,
};

function renderPage() {
  return renderWithQuery(
    <MemoryRouter>
      <ImportSharedConversation />
    </MemoryRouter>,
  );
}

describe('ImportSharedConversation', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    localStorage.clear();
    searchParams = new URLSearchParams({ url: 'https://relay.test/v/share-1#k=key' });
    readRelayShare.mockResolvedValue({ chunks: [conversation], last: 0 });
    vi.spyOn(api, 'projects').mockResolvedValue([
      { directory: '/local/repo' },
      { directory: '/remote/repo', remoteId: 'r1' },
      { directory: '/local/other' },
    ] as never);
    vi.spyOn(api, 'createSession').mockResolvedValue({ id: 'new-session' } as never);
  });

  it('forks into the project the user picks', async () => {
    renderPage();
    fireEvent.change(await screen.findByRole('combobox'), { target: { value: '/local/other' } });
    fireEvent.click(screen.getByRole('button', { name: /create local fork/i }));

    await waitFor(() =>
      expect(api.createSession).toHaveBeenCalledWith('/local/other', undefined, 'Debug the parser'),
    );
  });

  it('reports projects that cannot be loaded instead of rendering a fork form', async () => {
    vi.spyOn(api, 'projects').mockRejectedValue(new Error('projects unavailable'));
    renderPage();

    expect(await screen.findByRole('alert')).toHaveTextContent('projects unavailable');
    expect(screen.queryByRole('button', { name: /create local fork/i })).toBeNull();
  });

  it('keeps the user on the page when session creation fails', async () => {
    vi.spyOn(api, 'createSession').mockRejectedValue(new Error('opencode is unreachable'));
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: /create local fork/i }));

    expect(await screen.findByRole('alert')).toHaveTextContent('opencode is unreachable');
    expect(navigate).not.toHaveBeenCalled();
    // The button must return to an actionable state so a retry is possible.
    await waitFor(() =>
      expect(screen.getByRole('button', { name: /create local fork/i })).not.toBeDisabled(),
    );
  });

});

describe('ImportSharedConversation without a usable link', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.spyOn(api, 'projects').mockResolvedValue([{ directory: '/local/repo' }] as never);
  });

  it.each([
    ['missing', new URLSearchParams()],
    ['malformed', new URLSearchParams({ url: 'not a url' })],
  ])('explains a %s share link instead of a raw parser error', async (_name, params) => {
    searchParams = params;
    renderPage();

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(/share link/i);
    expect(alert).not.toHaveTextContent(/Invalid URL|Failed to construct/);
    expect(readRelayShare).not.toHaveBeenCalled();
    expect(screen.queryByRole('button', { name: /create local fork/i })).toBeNull();
  });
});

describe('ImportSharedConversation recovery', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.spyOn(api, 'projects').mockResolvedValue([{ directory: '/local/repo' }] as never);
  });

  it('opens a pasted share link and rejects one that is not a share link', async () => {
    searchParams = new URLSearchParams();
    renderPage();
    const field = await screen.findByRole('textbox', { name: 'Share link' });
    fireEvent.change(field, { target: { value: 'https://example.com/elsewhere' } });
    fireEvent.click(screen.getByRole('button', { name: 'Open link' }));
    expect(screen.getByRole('alert')).toHaveTextContent('not an ocman share link');
    expect(navigate).not.toHaveBeenCalled();

    fireEvent.change(field, { target: { value: ' https://relay.test/v/share-2#k=key ' } });
    fireEvent.click(screen.getByRole('button', { name: 'Open link' }));
    expect(navigate).toHaveBeenCalledWith(`/import-share?url=${encodeURIComponent('https://relay.test/v/share-2#k=key')}`);
  });

  it('retries a share that could not be read', async () => {
    searchParams = new URLSearchParams({ url: 'https://relay.test/v/share-1#k=key' });
    readRelayShare.mockRejectedValueOnce(new Error('relay share: 503')).mockResolvedValue({ chunks: [conversation], last: 0 });
    renderPage();
    expect(await screen.findByRole('alert')).toHaveTextContent('relay share: 503');
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByRole('button', { name: /create local fork/i })).toBeInTheDocument();
    expect(readRelayShare).toHaveBeenCalledTimes(2);
  });
});
