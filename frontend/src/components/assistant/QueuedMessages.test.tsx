// @vitest-environment jsdom
import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { QueuedMessages, type QueuedMessageItem } from './QueuedMessages';

const items: QueuedMessageItem[] = [
  { id: 'a', text: 'first', hasImages: false },
  { id: 'b', text: 'second', hasImages: false },
  { id: 'c', text: '', hasImages: true },
];

describe('QueuedMessages', () => {

  it('toggles expanded state when the text is clicked', () => {
    render(<QueuedMessages messages={items} />);
    const textBtn = screen.getByText('first');
    // Collapsed (clamped) by default.
    expect(textBtn.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(textBtn);
    expect(textBtn.getAttribute('aria-expanded')).toBe('true');
    fireEvent.click(textBtn);
    expect(textBtn.getAttribute('aria-expanded')).toBe('false');
  });

  it('says why a message was not sent', () => {
    render(<QueuedMessages messages={[{ id: 'a', text: 'use @btw-1', hasImages: false, error: 'btw-1 has no answer to share.' }]} />);
    // Outside the button, whose text is cut off after three lines.
    expect(screen.getByText('Not sent: btw-1 has no answer to share.').closest('button')).toBeNull();
  });

  it('marks a message queued by an agent instead of showing it as the user\'s', () => {
    const text = '<agent-message from="ocman.sessions">\n[Agent message] Sent by an agent through ocman.sessions, not the user. The message follows:\nTests passed\n</agent-message>';
    render(<QueuedMessages messages={[{ id: 'a', text, hasImages: false }]} />);
    expect(screen.getByText('Agent message: Tests passed').title).toBe('Agent message: Tests passed');
  });

  it('forwards remove and move intents with the right id and direction', () => {
    const onRemove = vi.fn();
    const onMove = vi.fn();
    render(<QueuedMessages messages={items} onRemove={onRemove} onMove={onMove} />);

    fireEvent.click(screen.getAllByLabelText('Remove from queue')[1]);
    expect(onRemove).toHaveBeenCalledWith('b');

    fireEvent.click(screen.getAllByLabelText('Move down')[0]);
    expect(onMove).toHaveBeenCalledWith('a', 1);

    fireEvent.click(screen.getAllByLabelText('Move up')[1]);
    expect(onMove).toHaveBeenCalledWith('b', -1);
  });

});
