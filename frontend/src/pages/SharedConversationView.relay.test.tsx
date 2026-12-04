// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { SharedConversationView } from './SharedConversationView';
import type { SharedConversation } from '../lib/api.types';
import { useConversationViewSetting } from '../lib/conversationView';
import { useUiStore } from '../lib/uiStore';

vi.mock('../components/OcmanRuntimeProvider', () => ({
  OcmanRuntimeProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));
vi.mock('../components/AssistantThread', () => ({
  AssistantThread: function TestThread() {
    const showTools = useConversationViewSetting('showToolDetails');
    return <div data-testid="thread">{showTools ? 'Tools visible' : 'Tools hidden'}</div>;
  },
}));

vi.mock('react-router-dom', async () => {
  const actual = await vi.importActual<typeof import('react-router-dom')>('react-router-dom');
  return { ...actual, useParams: () => ({ token: 'share-1' }) };
});

const readRelayShare = vi.fn();
vi.mock('../lib/relayShare', async () => {
  const actual = await vi.importActual<typeof import('../lib/relayShare')>('../lib/relayShare');
  return { ...actual, readRelayShare: (...args: unknown[]) => readRelayShare(...args), relayPollMs: 3000 };
});

function chunk(overrides: Partial<SharedConversation>): SharedConversation {
  return { session: null, messages: [], parts: [], readOnly: true, ...overrides };
}

function renderRelayView() {
  return render(
    <MemoryRouter>
      <SharedConversationView relay />
    </MemoryRouter>,
  );
}

describe('SharedConversationView (relay)', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.location.hash = '#k=the-key';
  });

  afterEach(() => {
    vi.useRealTimers();
    window.location.hash = '';
  });

  it('times out a stalled relay read and retries from the last committed cursor', async () => {
    vi.useFakeTimers();
    let finish!: (value: unknown) => void;
    readRelayShare.mockResolvedValueOnce({ chunks: [chunk({ session: { id: 's1', title: 'First' } as never })], last: 0 })
      .mockReturnValueOnce(new Promise(resolve => { finish = resolve; }))
      .mockResolvedValue({ chunks: [chunk({ session: { id: 's1', title: 'Recovered' } as never })], last: 1 });
    const view = renderRelayView();
    try {
      await act(async () => {});
      await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
      const stalledSignal = readRelayShare.mock.calls[1][3] as AbortSignal;
      await act(async () => { await vi.advanceTimersByTimeAsync(18_000); });
      expect(stalledSignal.aborted).toBe(true);
      expect(readRelayShare).toHaveBeenNthCalledWith(3, 'share-1', 'the-key', 1, expect.any(AbortSignal));
      expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Recovered');
      await act(async () => { finish({ chunks: [chunk({ session: { id: 's1', title: 'Obsolete' } as never })], last: 20 }); });
      expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Recovered');
    } finally { view.unmount(); }
  });

  it('restores the retained conversation after a timeout and an empty successful poll', async () => {
    vi.useFakeTimers();
    readRelayShare.mockResolvedValueOnce({ chunks: [chunk({ session: { id: 's1', title: 'Retained' } as never })], last: 0 })
      .mockReturnValueOnce(new Promise(() => {}))
      .mockResolvedValue({ chunks: [], last: -1 });
    const view = renderRelayView();
    try {
      await act(async () => {});
      await act(async () => { await vi.advanceTimersByTimeAsync(18_000); });
      expect(screen.getByTestId('shared-error')).toBeInTheDocument();
      await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
      expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Retained');
      expect(readRelayShare).toHaveBeenLastCalledWith('share-1', 'the-key', 1, expect.any(AbortSignal));
    } finally { view.unmount(); }
  });

  it('does not poll hidden shares and refreshes immediately on return', async () => {
    vi.useFakeTimers();
    let hidden = true;
    const visibility = vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    readRelayShare.mockResolvedValue({ chunks: [], last: -1 });
    const view = renderRelayView();
    try {
      await act(async () => { await vi.advanceTimersByTimeAsync(12_000); });
      expect(readRelayShare).not.toHaveBeenCalled();
      await act(async () => { hidden = false; document.dispatchEvent(new Event('visibilitychange')); });
      expect(readRelayShare).toHaveBeenCalledTimes(1);
      act(() => { hidden = true; document.dispatchEvent(new Event('visibilitychange')); });
      await act(async () => { await vi.advanceTimersByTimeAsync(12_000); });
      expect(readRelayShare).toHaveBeenCalledTimes(1);
    } finally { view.unmount(); visibility.mockRestore(); }
  });

  it('serializes a pending relay read across hide/resume and preserves its cursor', async () => {
    vi.useFakeTimers();
    let hidden = false;
    const visibility = vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    let finish!: (value: unknown) => void;
    readRelayShare.mockReturnValueOnce(new Promise((resolve) => { finish = resolve; }));
    readRelayShare.mockResolvedValue({ chunks: [], last: 0 });
    const view = renderRelayView();
    try {
      expect(readRelayShare).toHaveBeenCalledTimes(1);
      act(() => { hidden = true; document.dispatchEvent(new Event('visibilitychange')); });
      act(() => { hidden = false; document.dispatchEvent(new Event('visibilitychange')); });
      await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
      expect(readRelayShare).toHaveBeenCalledTimes(1);
      await act(async () => { finish({ chunks: [chunk({ session: { id: 's1', title: 'Latest' } as never })], last: 0 }); });
      await act(async () => { await vi.advanceTimersByTimeAsync(3000); });
      expect(readRelayShare).toHaveBeenLastCalledWith('share-1', 'the-key', 1, expect.anything());
      expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Latest');
    } finally { view.unmount(); visibility.mockRestore(); }
  });

  it('decrypts with the key from the fragment, which is never sent to the relay', async () => {
    readRelayShare.mockResolvedValue({
      chunks: [chunk({ session: { id: 's1', title: 'From the relay' } as never })],
      last: 0,
    });

    renderRelayView();

    await screen.findByTestId('shared-conversation');
    expect(readRelayShare).toHaveBeenCalledWith('share-1', 'the-key', 0, expect.anything());
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('From the relay');
  });

  it('refuses to load without a key rather than asking the relay for one', async () => {
    window.location.hash = '';
    renderRelayView();

    expect(await screen.findByTestId('shared-error')).toHaveTextContent('Missing share decryption key');
    expect(readRelayShare).not.toHaveBeenCalled();
  });

  it('polls from the next sequence and merges later turns in', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    readRelayShare
      .mockResolvedValueOnce({
        chunks: [chunk({ session: { id: 's1', title: 'First' } as never, view: { showToolDetails: false } })],
        last: 0,
      })
      .mockResolvedValueOnce({
        chunks: [chunk({ session: { id: 's1', title: 'Renamed later' } as never })],
        last: 1,
      })
      .mockResolvedValue({ chunks: [], last: -1 });

    renderRelayView();
    await screen.findByTestId('shared-conversation');
    expect(screen.getByTestId('thread')).toHaveTextContent('Tools hidden');
    expect(useUiStore.getState().showToolDetails).toBe(true);

    await vi.advanceTimersByTimeAsync(3000);

    await waitFor(() =>
      expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Renamed later'),
    );
    expect(screen.getByTestId('thread')).toHaveTextContent('Tools hidden');
    // The second poll must resume after the last seen chunk, not refetch
    // the whole log every three seconds.
    expect(readRelayShare).toHaveBeenNthCalledWith(2, 'share-1', 'the-key', 1, expect.anything());
  });

  it('keeps the rendered conversation when a later poll returns nothing', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    readRelayShare
      .mockResolvedValueOnce({ chunks: [chunk({ session: { id: 's1', title: 'Stable' } as never })], last: 0 })
      .mockResolvedValue({ chunks: [], last: -1 });

    renderRelayView();
    await screen.findByTestId('shared-conversation');
    expect(screen.getByTestId('thread')).toHaveTextContent('Tools visible');

    await vi.advanceTimersByTimeAsync(9000);

    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Stable');
  });

  it('only overrides hidden tools while printing with collapse disabled', async () => {
    readRelayShare.mockResolvedValue({ chunks: [chunk({ view: { showToolDetails: false } })], last: 0 });
    renderRelayView();
    const thread = await screen.findByTestId('thread');
    const collapse = screen.getByRole('checkbox', { name: 'Collapse tool outputs' });
    fireEvent(window, new Event('beforeprint'));
    expect(thread).toHaveTextContent('Tools hidden');
    fireEvent(window, new Event('afterprint'));
    fireEvent.click(collapse);
    expect(thread).toHaveTextContent('Tools hidden');
    fireEvent(window, new Event('beforeprint'));
    expect(thread).toHaveTextContent('Tools visible');
    fireEvent(window, new Event('afterprint'));
    expect(thread).toHaveTextContent('Tools hidden');
  });

  it('reports a failed load', async () => {
    readRelayShare.mockRejectedValue(new Error('relay share: 404'));
    renderRelayView();

    expect(await screen.findByTestId('shared-error')).toHaveTextContent('Failed to load or decrypt');
  });

  it('ignores an abort from unmounting mid-request', async () => {
    readRelayShare.mockRejectedValue(new DOMException('aborted', 'AbortError'));
    renderRelayView();

    // An abort is the normal teardown path, not an error to show.
    await waitFor(() => expect(readRelayShare).toHaveBeenCalled());
    expect(screen.queryByTestId('shared-error')).toBeNull();
    expect(screen.getByTestId('shared-loading')).toBeInTheDocument();
  });

  it('offers a local fork instead of a server-side markdown export', async () => {
    readRelayShare.mockResolvedValue({
      chunks: [chunk({ session: { id: 's1', title: 'Shared' } as never })],
      last: 0,
    });

    renderRelayView();
    await screen.findByTestId('shared-conversation');

    // Forking happens in the recipient's own ocman: the relay cannot
    // read the conversation, so it cannot render an export.
    expect(screen.getByTestId('shared-fork-local')).toHaveAttribute(
      'href',
      expect.stringContaining('/import-share?url='),
    );
    expect(screen.queryByTestId('shared-download-md')).toBeNull();
  });

  it('renders an artifact share and stops polling', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:x'), revokeObjectURL: vi.fn() }));
    readRelayShare.mockResolvedValue({
      chunks: [],
      last: 1,
      artifact: {
        title: 'Shared report',
        links: [{ url: 'https://example.com', label: 'Example' }],
        files: [
          { name: 'data.bin', mime: 'application/octet-stream', size: 3, blob: new Blob(['abc']) },
          { name: 'board.html', mime: 'text/html', size: 7, blob: new Blob(['<p>x</p>']) },
        ],
      },
    });

    renderRelayView();
    await screen.findByTestId('shared-artifact');
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Shared report');
    expect(screen.getByRole('link', { name: 'Example' })).toHaveAttribute('href', 'https://example.com');
    // Object URLs are created in an effect, one render after the artifact
    // itself appears; wait for it rather than racing the effect flush.
    expect(await screen.findByRole('link', { name: 'Download data.bin' })).toHaveAttribute('href', 'blob:x');
    expect(screen.queryByTestId('thread')).toBeNull();
    // Shared views never offer script execution: the frame stays fully sandboxed.
    expect(screen.getByTestId('artifact-preview-html')).toHaveAttribute('sandbox', '');
    expect(screen.getByText('Scripts are disabled in this preview. Download the file to use it interactively.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /run scripts/i })).toBeNull();

    await vi.advanceTimersByTimeAsync(10_000);
    expect(readRelayShare).toHaveBeenCalledTimes(1);
    vi.unstubAllGlobals();
  });
});
