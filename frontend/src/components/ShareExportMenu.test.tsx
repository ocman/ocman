// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ShareLinkModal } from './ShareExportMenu';
import { useUiStore } from '../lib/uiStore';

vi.mock('../lib/api', () => ({
  api: {
    listShareLinks: vi.fn(),
    createShareLink: vi.fn(),
    revokeShareLink: vi.fn(),
  },
}));
const copyToClipboard = vi.fn();
vi.mock('../lib/clipboard', () => ({ copyToClipboard: (v: string) => copyToClipboard(v) }));
import { api } from '../lib/api';

const relayLink = { token: 'tok', url: 'https://relay.example.com/v/id#k=key', createdAt: 1 };

describe('ShareLinkModal', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    copyToClipboard.mockResolvedValue(true);
  });

  it('keeps a newly created link available when automatic copying fails', async () => {
    vi.mocked(api.listShareLinks).mockResolvedValue([]);
    vi.mocked(api.createShareLink).mockResolvedValue(relayLink);
    copyToClipboard.mockResolvedValue(false);
    render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);
    fireEvent.click(screen.getByRole('button', { name: 'Create share link' }));
    expect(await screen.findByLabelText('Relay share URL')).toHaveValue(relayLink.url);
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not copy to clipboard');
    expect(screen.getByTestId('share-copy-link')).not.toHaveTextContent('Copied!');
  });

  it('keeps the dialog open while a new encrypted link is being created', async () => {
    let finish!: (value: typeof relayLink) => void;
    vi.mocked(api.listShareLinks).mockResolvedValue([]);
    vi.mocked(api.createShareLink).mockReturnValue(new Promise((resolve) => { finish = resolve; }));
    const onClose = vi.fn();
    render(<ShareLinkModal sessionId="s1" onClose={onClose} />);
    fireEvent.click(screen.getByRole('button', { name: 'Create share link' }));
    expect(screen.getByRole('button', { name: 'Close share link dialog' })).toBeDisabled();
    fireEvent.keyDown(window, { key: 'Escape' });
    fireEvent.click(screen.getByTestId('share-link-backdrop'));
    expect(onClose).not.toHaveBeenCalled();
    await act(async () => { finish(relayLink); });
    expect(screen.getByLabelText('Relay share URL')).toHaveValue(relayLink.url);
    expect(screen.getByRole('button', { name: 'Close share link dialog' })).toBeEnabled();
  });

  it('shares the session\'s effective collapse agent activity preference', async () => {
    const initial = useUiStore.getState();
    useUiStore.setState({ collapseAgentActivity: false, sessionCollapseAgentActivity: { s1: true } });
    try {
      vi.mocked(api.listShareLinks).mockResolvedValue([]);
      vi.mocked(api.createShareLink).mockResolvedValue(relayLink);
      render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);
      fireEvent.click(screen.getByRole('button', { name: 'Create share link' }));
      await waitFor(() => expect(api.createShareLink).toHaveBeenCalledWith('s1', expect.objectContaining({ collapseAgentActivity: true })));
    } finally {
      useUiStore.setState({
        collapseAgentActivity: initial.collapseAgentActivity,
        sessionCollapseAgentActivity: initial.sessionCollapseAgentActivity,
      });
    }
  });

  it('shows only the relay URL', async () => {
    vi.mocked(api.listShareLinks).mockResolvedValue([{
      token: 'tok',
      url: 'https://relay.example.com/v/id#k=key',
      createdAt: 1,
    }]);
    render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);

    expect(await screen.findByLabelText('Relay share URL')).toHaveValue('https://relay.example.com/v/id#k=key');
    expect(screen.queryByLabelText('Local share URL')).not.toBeInTheDocument();
  });

  it('reports a failure to list existing links', async () => {
    vi.mocked(api.listShareLinks).mockRejectedValue(new Error('backend is down'));
    render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);

    expect(await screen.findByRole('alert')).toHaveTextContent('backend is down');
  });

  it('drops a revoked link from the list', async () => {
    vi.mocked(api.listShareLinks).mockResolvedValue([relayLink]);
    vi.mocked(api.revokeShareLink).mockResolvedValue(undefined as never);
    render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);

    fireEvent.click(await screen.findByTestId('share-revoke-link'));

    await waitFor(() => expect(screen.queryByLabelText('Relay share URL')).toBeNull());
    expect(api.revokeShareLink).toHaveBeenCalledWith('s1', 'tok');
    expect(await screen.findByText('No active share links.')).toBeInTheDocument();
  });

  it('keeps the link listed when revoking fails', async () => {
    vi.mocked(api.listShareLinks).mockResolvedValue([relayLink]);
    vi.mocked(api.revokeShareLink).mockRejectedValue(new Error('relay refused'));
    render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);

    fireEvent.click(await screen.findByTestId('share-revoke-link'));

    expect(await screen.findByRole('alert')).toHaveTextContent('relay refused');
    // The link is still live on the relay, so it must stay visible.
    expect(screen.getByLabelText('Relay share URL')).toBeInTheDocument();
  });
});
