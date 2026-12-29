// @vitest-environment jsdom
import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { Composer } from './Composer';
import { api, BackendUnavailableError } from '../../lib/api';

vi.mock('../../lib/useCapabilities', async (importOriginal) => ({
  ...await importOriginal<typeof import('../../lib/useCapabilities')>(),
  usePlatformCapabilities: () => ({ agentCatalog: true }),
}));

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('Composer queue', () => {
  it('offers to queue a rejected message even when the session looks idle', async () => {
    const onSend = vi.fn().mockRejectedValueOnce(new Error('platforms: session is currently processing a prompt'));
    render(<Composer sessionId="busy" isRunning={false} onSend={onSend} />);
    const input = screen.getByRole('textbox');
    fireEvent.input(input, { target: { value: 'make pr when done' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    const queue = await screen.findByRole('button', { name: 'Queue message' });
    expect(screen.getByText(/agent is still working/i)).toBeVisible();
    expect(input).toHaveValue('make pr when done');
    expect(onSend).toHaveBeenCalledOnce();
    fireEvent.click(queue);
    expect(onSend).toHaveBeenLastCalledWith('make pr when done', undefined, true, undefined, expect.any(String));
    expect(input).toHaveValue('');
    expect(screen.queryByText(/agent is still working/i)).toBeNull();
  });

  it('renders queued shell commands in the follow-up queue', () => {
    const onCancelQueuedShell = vi.fn();
    render(<Composer isRunning queuedShellCommand="git status" onCancelQueuedShell={onCancelQueuedShell} />);

    expect(screen.getByRole('list', { name: 'Queued follow-up messages' })).toHaveTextContent('!git status');
    expect(screen.queryByTestId('shell-queued')).not.toBeInTheDocument();
    fireEvent.click(screen.getByLabelText('Cancel queued shell command'));
    expect(onCancelQueuedShell).toHaveBeenCalledOnce();
  });

});

describe('Composer input', () => {

  it.each(['image', 'file'])('shows send for a %s-only draft while running', (kind) => {
    render(<Composer isRunning initialAttachments={{
      images: kind === 'image' ? [{ url: 'data:image/png;base64,abc', mime: 'image/png' }] : [],
      files: kind === 'file' ? [{ path: '/tmp/notes.txt', name: 'notes.txt', mime: 'text/plain' }] : [],
    }} />);
    expect(screen.getByRole('button', { name: 'Send message' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Stop generation' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: kind === 'image' ? 'Remove image attachment 1' : 'Remove attached file notes.txt, attachment 1' }));
    expect(screen.getByRole('button', { name: 'Stop generation' })).toBeInTheDocument();
  });

  it('does not replay a queued send when REST reports uncertain native admission', async () => {
    vi.useFakeTimers();
    // The remote accepted the prompt but its response was lost. REST
    // returns 422, rather than the retryable 503 unavailable response.
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(
      'Follow-up delivery could not be confirmed. Check the conversation and queue before retrying.',
      { status: 422 },
    )));
    const onSend = vi.fn((text: string, _images: unknown, queue?: boolean) =>
      api.sendMessage('s1', text, undefined, undefined, undefined, undefined, 'r-box:opencode', queue));
    render(<Composer isRunning onSend={onSend} />);
    const input = screen.getByRole('textbox');
    fireEvent.input(input, { target: { value: 'later' } });
    fireEvent.keyDown(input, { key: 'Enter', ctrlKey: true });
    await act(async () => {});
    await act(async () => { vi.advanceTimersByTime(120_000); });
    expect(onSend).toHaveBeenCalledTimes(1);
    expect(onSend.mock.calls[0][2]).toBe(true);
    expect(input).toHaveValue('later');
    expect(screen.getByRole('alert')).toHaveTextContent('Check the conversation and queue before retrying');
    expect(input).not.toBeDisabled();
  });
  it.each([
    ['touch-only', true, false, false],
    ['fine-pointer', false, true, true],
    ['hybrid', true, true, true],
    ['unknown pointer', undefined, undefined, true],
  ])('%s device focus after switching sessions: %s', async (_device, coarse, fine, expectedFocus) => {
    if (coarse !== undefined) {
      vi.stubGlobal('matchMedia', vi.fn((query: string) => ({
        matches: query === '(any-pointer: coarse)' ? coarse : fine, addEventListener: vi.fn(), removeEventListener: vi.fn(),
      })));
    }
    const { rerender } = render(<Composer key="session-a" sessionId="session-a" isRunning={false} />);

    rerender(<Composer key="session-b" sessionId="session-b" isRunning={false} />);
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 1)); });

    expect(document.activeElement === screen.getByRole('textbox')).toBe(expectedFocus);
  });

  it('moves through the slash menu with Tab and Shift+Tab', () => {
    Element.prototype.scrollIntoView = vi.fn();
    render(<Composer isRunning={false} />);
    const input = screen.getByRole('textbox');
    fireEvent.input(input, { target: { value: '/re' } });
    const selected = () => screen.getAllByRole('option').findIndex((o) => o.getAttribute('aria-selected') === 'true');

    expect(selected()).toBe(0);
    fireEvent.keyDown(input, { key: 'Tab' });
    expect(selected()).toBe(1);
    fireEvent.keyDown(input, { key: 'Tab', shiftKey: true });
    expect(selected()).toBe(0);
    // still navigating, not selecting: the menu stays open with the typed text
    expect(input).toHaveValue('/re');
  });

  // Enter sends now (mid-turn included); Ctrl/Cmd+Enter is the explicit
  // "hold this for the next idle edge" gesture (#58).
  it.each([
    ['Enter', {}, false],
    ['Ctrl+Enter', { ctrlKey: true }, true],
    ['Cmd+Enter', { metaKey: true }, true],
  ])('routes %s to onSend with queue=%o', async (_label, modifiers, expected) => {
    const onSend = vi.fn().mockResolvedValue(undefined);
    render(<Composer isRunning onSend={onSend} />);
    const input = screen.getByRole('textbox');

    fireEvent.input(input, { target: { value: 'follow up' } });
    fireEvent.keyDown(input, { key: 'Enter', ...modifiers });
    await act(async () => {});

    expect(onSend).toHaveBeenCalledWith('follow up', undefined, expected, undefined, expect.any(String));
  });

  // The textarea is disabled while sending, and a real browser blurs a
  // focused control when it becomes disabled — re-enabling does not put
  // focus back, so the caret was lost after every Enter.
  //
  // jsdom implements neither half of that: it does not blur on disable,
  // and `.blur()` on an already-disabled element is a no-op. So the drop
  // to <body> is staged here by focusing a throwaway element and removing
  // it. The faithful version of this lives in e2e/composer.spec.ts, in a
  // real browser; this one pins the restore logic cheaply.
  const dropFocusToBody = () => {
    const sacrifice = document.createElement('input');
    document.body.appendChild(sacrifice);
    sacrifice.focus();
    sacrifice.remove();
  };

  it('returns focus to the textarea after a send completes', async () => {
    const onSend = vi.fn().mockResolvedValue(undefined);
    render(<Composer isRunning onSend={onSend} />);
    const input = screen.getByRole('textbox') as HTMLTextAreaElement;

    // Let the mount auto-focus settle first. It runs on a setTimeout(0)
    // and re-focuses the composer whenever the active element is not a
    // text field — if it is still pending it lands after the drop below
    // and hides whether the send restored focus or not.
    await act(async () => { await new Promise((r) => setTimeout(r, 1)); });

    input.focus();
    expect(document.activeElement).toBe(input);

    fireEvent.input(input, { target: { value: 'hello' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    dropFocusToBody(); // what the browser does when `disabled` flips on
    expect(document.activeElement).toBe(document.body);
    await act(async () => {});

    expect(document.activeElement).toBe(input);
  });

  it('keeps the draft locked and retries while the backend is unavailable', async () => {
    vi.useFakeTimers();
    const onRetryChange = vi.fn();
    const onSend = vi.fn()
      .mockRejectedValueOnce(new BackendUnavailableError())
      .mockResolvedValueOnce(undefined);
    render(<Composer isRunning={false} onSend={onSend} onRetryChange={onRetryChange} />);
    const input = screen.getByRole('textbox');

    fireEvent.input(input, { target: { value: 'keep this message' } });
    fireEvent.keyDown(input, { key: 'Enter' });

    await act(async () => {});
    expect(input).toHaveValue('keep this message');
    expect(input).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Sending message' })).toBeDisabled();
    expect(onRetryChange).toHaveBeenCalledWith(1);

    await act(async () => { vi.advanceTimersByTime(1_000); });
    expect(onSend).toHaveBeenCalledTimes(2);
    expect(onRetryChange).toHaveBeenLastCalledWith(null);
    expect(input).toHaveValue('');
    expect(input).not.toBeDisabled();
  });

  // #459: with the backend down the retry loop must be bounded (with
  // backoff), then give up — unlocking the composer with the draft
  // intact so the user can edit, copy, or retry deliberately. The old
  // loop retried every second forever and kept the composer locked.
  it('gives up after bounded backoff and unlocks with the draft intact', async () => {
    vi.useFakeTimers();
    const onSend = vi.fn().mockRejectedValue(new BackendUnavailableError());
    render(<Composer isRunning={false} onSend={onSend} />);
    const input = screen.getByRole('textbox');

    fireEvent.input(input, { target: { value: 'do not lose me' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    await act(async () => {});
    expect(onSend).toHaveBeenCalledTimes(1);

    // Exhaust the backoff schedule (1s, 2s, 4s, 8s, 16s) plus slack.
    for (let i = 0; i < 10; i++) {
      await act(async () => { vi.advanceTimersByTime(20_000); });
    }

    // Bounded: initial attempt + 5 retries, then no more ticks fire.
    expect(onSend).toHaveBeenCalledTimes(6);
    await act(async () => { vi.advanceTimersByTime(60_000); });
    expect(onSend).toHaveBeenCalledTimes(6);

    // Unlocked, draft preserved.
    expect(input).toHaveValue('do not lose me');
    expect(input).not.toBeDisabled();

    // The retries are one send, however long they took; submitting again is another.
    fireEvent.keyDown(input, { key: 'Enter' });
    await act(async () => {});
    const ids = onSend.mock.calls.map((call) => call[4]);
    expect(ids[0]).toEqual(expect.any(String));
    expect(new Set(ids.slice(0, 6)).size).toBe(1);
    expect(ids[6]).not.toBe(ids[0]);
  });
});
