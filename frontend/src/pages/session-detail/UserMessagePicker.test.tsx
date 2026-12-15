// @vitest-environment jsdom

import { fireEvent, render, screen } from '@testing-library/react';
import { beforeAll, describe, expect, it, vi } from 'vitest';
import type { Message, Part } from '../../lib/api';
import { UserMessagePicker } from './UserMessagePicker';



beforeAll(() => {
  Element.prototype.scrollIntoView = vi.fn();
});

describe('UserMessagePicker jump mode', () => {
  it('only offers executable fork points', () => {
    render(<UserMessagePicker open mode="fork" messages={[{ ...jumpMessages[0], id: 'segment0_x' }]} parts={[{ ...jumpParts[0], messageId: 'segment0_x' }]} onSelect={vi.fn()} onClose={vi.fn()} />);
    expect(screen.queryByText('First prompt')).not.toBeInTheDocument();
  });
  const jumpMessages: Message[] = [
    { id: 'user-1', sessionId: 's1', timeCreated: 1_700_000_000_000, data: { role: 'user' } },
    { id: 'assistant-1', sessionId: 's1', timeCreated: 1_700_000_001_000, data: { role: 'assistant' } },
    { id: 'user-2', sessionId: 's1', timeCreated: 1_700_000_002_000, data: { role: 'user' } },
  ];
  const jumpParts: Part[] = [
    { id: 'p1', messageId: 'user-1', sessionId: 's1', data: { type: 'text', text: 'First prompt' } },
    { id: 'p2', messageId: 'assistant-1', sessionId: 's1', data: { type: 'text', text: 'Assistant reply' } },
    { id: 'p3', messageId: 'user-2', sessionId: 's1', data: { type: 'image', mime: 'image/png', url: 'data:image/png;base64,abc' } },
  ];

  it('lists every user message and selects its message ID', () => {
    const onSelect = vi.fn();
    render(
      <UserMessagePicker open mode="jump" messages={jumpMessages} parts={jumpParts} onSelect={onSelect} onClose={vi.fn()} />,
    );

    expect(screen.getByText('First prompt')).toBeInTheDocument();
    expect(screen.getByText('Message without text')).toBeInTheDocument();
    expect(screen.queryByText('Assistant reply')).not.toBeInTheDocument();
    expect(screen.queryByText('Full session')).not.toBeInTheDocument();
    expect(screen.getByPlaceholderText('Search 2 user messages')).toBeInTheDocument();

    fireEvent.click(screen.getByText('First prompt'));
    expect(onSelect).toHaveBeenCalledWith('user-1');
  });
});
