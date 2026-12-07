// @vitest-environment jsdom
import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { ExplorationMessage, ExplorationPart } from '../../lib/exploration';
import { useUiStore } from '../../lib/uiStore';
import { PrintCollapseContext } from '../../lib/printCollapseContext';
import { ExplorationContent } from './ExplorationContent';

const state = vi.hoisted(() => ({ current: {} as { message: ExplorationMessage; thread: { messages: ExplorationMessage[] } } }));
vi.mock('@assistant-ui/react', () => ({
  useAuiState: (selector: (value: typeof state.current) => unknown) => selector(state.current),
  MessagePrimitive: {
    Content: () => <div>Normal content</div>,
    PartByIndex: ({ index }: { index: number }) => <div>Part {index}</div>,
  },
}));

const tool = (label: string, status = 'completed'): ExplorationPart => ({
  type: 'tool-call', toolCallId: label, toolName: '__read__', argsText: label, args: {},
  artifact: { explorationStatus: status },
});
function setMessages(content: ExplorationMessage['content'], following: ExplorationMessage['content'] = []) {
  const messages: ExplorationMessage[] = [{ id: 'a', role: 'assistant', content, metadata: { custom: {} } }];
  if (following.length) messages.push({ id: 'b', role: 'assistant', content: following, metadata: { custom: {} } });
  state.current = { message: messages[0], thread: { messages } };
}

beforeEach(() => {
  useUiStore.setState({ compactToolCalls: true });
  setMessages([tool('Grep Session'), tool('Read http.go'), tool('Read native.go')], [tool('Grep Status'), tool('Read activity.go'), tool('Read client.go')]);
});
afterEach(() => useUiStore.setState({ compactToolCalls: false }));

describe('compact exploration content', () => {
  it.each([
    [['Read a.go'], 'Explored: 1 file'],
    [['Read a.go', 'Read b.go'], 'Explored: 2 files'],
    [['Grep Session'], 'Explored: 1 search'],
    [['Grep Session', 'Glob **/*.go'], 'Explored: 2 searches'],
  ])('omits empty categories for %j', (labels, expected) => {
    setMessages(labels.map(label => tool(label)));
    render(<ExplorationContent />);
    expect(screen.getByText(expected)).toBeVisible();
    expect(screen.queryByText(/0 (searches|files)/)).not.toBeInTheDocument();
  });

  it('updates the running label and counts without closing an expanded group', () => {
    setMessages([tool('Read a.go', 'pending')]);
    const { rerender } = render(<ExplorationContent />);
    const summary = screen.getByText('Exploring: 1 file');
    fireEvent.click(summary);
    setMessages([tool('Read a.go'), tool('Grep b', 'running')]);
    rerender(<ExplorationContent />);
    expect(screen.getByText('Exploring: 1 search 1 file').closest('details')).toHaveAttribute('open');
    setMessages([tool('Read a.go'), tool('Grep b')]);
    rerender(<ExplorationContent />);
    expect(screen.getByText('Explored: 1 search 1 file').closest('details')).toHaveAttribute('open');
  });

  it('does not repeat a group in its following message', () => {
    state.current.message = state.current.thread.messages[1];
    const { container } = render(<ExplorationContent />);
    expect(container).toBeEmptyDOMElement();
  });

  it('groups runs inside mixed messages without swallowing text, images, or other tools', () => {
    setMessages([
      { type: 'text', text: 'Checking' }, tool('Grep A'), tool('Read a.go'),
      { type: 'image', image: 'https://example.com/a.png' }, tool('Read b.go'),
      { ...tool('command'), toolName: 'bash' },
    ]);
    render(<ExplorationContent />);
    expect(screen.getByText('Part 0')).toBeInTheDocument();
    expect(screen.getByText('Part 3')).toBeInTheDocument();
    expect(screen.getByText('Part 5')).toBeInTheDocument();
    expect(screen.getByText('Explored: 1 search 1 file')).toBeInTheDocument();
    expect(screen.getByText('Explored: 1 file')).toBeInTheDocument();
  });

  it('expands for printing unless print collapse is requested', () => {
    const { rerender } = render(<ExplorationContent />);
    act(() => window.dispatchEvent(new Event('beforeprint')));
    expect(screen.getByText(/Explored/).closest('details')).toHaveAttribute('open');
    rerender(<PrintCollapseContext.Provider value={true}><ExplorationContent /></PrintCollapseContext.Provider>);
    expect(screen.getByText(/Explored/).closest('details')).not.toHaveAttribute('open');
  });
});
