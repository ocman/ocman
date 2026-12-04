// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { ShareLinkModal } from './ShareExportMenu';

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
import { useUiStore } from '../lib/uiStore';

const relayLink = { token: 'tok', url: 'https://relay.example.com/v/id#k=key', createdAt: 1 };

describe('ShareLinkModal', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    copyToClipboard.mockResolvedValue(true);
  });

  it('uses the shared modal, header, buttons and read-only URL field', async () => {
    vi.mocked(api.listShareLinks).mockResolvedValue([relayLink]);
    render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);
    const dialog = screen.getByRole('dialog', { name: 'Public share link' });
    expect(dialog).toHaveClass('oc-modal');
    expect(within(dialog).getByTestId('modal-header')).toBeInTheDocument();
    expect(await screen.findByLabelText('Relay share URL')).toHaveClass('oc-field');
    for (const button of within(dialog).getAllByRole('button')) expect(button).toHaveClass('oc-button');
    expect(screen.getByRole('button', { name: 'Revoke' })).toHaveClass('oc-button--danger');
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

  it('captures the current conversation settings when the link is created', async () => {
    vi.mocked(api.listShareLinks).mockResolvedValue([]);
    vi.mocked(api.createShareLink).mockResolvedValue(relayLink);
    const previous = useUiStore.getState();
    const view = { showToolDetails: false, compactToolCalls: true, collapseAgentActivity: true, showReasoning: false, showMessageMetadata: true };
    try {
      render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);
      useUiStore.setState(view);
      fireEvent.click(screen.getByRole('button', { name: 'Create share link' }));
      await screen.findByLabelText('Relay share URL');
      expect(api.createShareLink).toHaveBeenCalledWith('s1', view);
    } finally {
      useUiStore.setState(previous);
    }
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

  // A failed publish is nearly always operational (relay down, over the
  // size cap). The modal must show the server's explanation verbatim
  // rather than a generic fallback that hides it.
  it('surfaces the server explanation when creating a link fails', async () => {
    vi.mocked(api.listShareLinks).mockResolvedValue([]);
    vi.mocked(api.createShareLink).mockRejectedValue(
      new Error('share relay http://localhost:8231 is unreachable: connection refused'),
    );
    render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);

    fireEvent.click(await screen.findByTestId('share-create-link'));

    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent('is unreachable');
    expect(alert).toHaveTextContent('http://localhost:8231');
    expect(alert).not.toHaveTextContent('Failed to create share link');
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

  it('says so when a session has no links yet', async () => {
    vi.mocked(api.listShareLinks).mockResolvedValue([]);
    render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);

    expect(await screen.findByText('No active share links.')).toBeInTheDocument();
  });

  it('lists a newly created link and copies it without a second click', async () => {
    vi.mocked(api.listShareLinks).mockResolvedValue([]);
    vi.mocked(api.createShareLink).mockResolvedValue(relayLink);
    render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);

    fireEvent.click(await screen.findByTestId('share-create-link'));

    expect(await screen.findByLabelText('Relay share URL')).toHaveValue(relayLink.url);
    // The link is useless until it reaches the clipboard, so minting one
    // copies it straight away.
    expect(copyToClipboard).toHaveBeenCalledWith(relayLink.url);
    await waitFor(() => expect(screen.getByTestId('share-copy-link')).toHaveTextContent('Copied!'));
  });

  it('confirms a manual copy', async () => {
    vi.mocked(api.listShareLinks).mockResolvedValue([relayLink]);
    render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);

    fireEvent.click(await screen.findByTestId('share-copy-link'));

    await waitFor(() => expect(screen.getByTestId('share-copy-link')).toHaveTextContent('Copied!'));
  });

  it('warns when the clipboard is unavailable instead of claiming success', async () => {
    vi.mocked(api.listShareLinks).mockResolvedValue([relayLink]);
    copyToClipboard.mockResolvedValue(false);
    render(<ShareLinkModal sessionId="s1" onClose={() => {}} />);

    fireEvent.click(await screen.findByTestId('share-copy-link'));

    expect(await screen.findByRole('alert')).toHaveTextContent('Could not copy to clipboard');
    expect(screen.getByTestId('share-copy-link')).not.toHaveTextContent('Copied!');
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
