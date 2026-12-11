// @vitest-environment jsdom

import { render, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';
import type { ThreadMessage } from '@assistant-ui/react';

let currentMessage!: ThreadMessage;

vi.mock('@assistant-ui/react', () => ({
  useAuiState: (selector: (state: { message: ThreadMessage }) => unknown) => selector({ message: currentMessage }),
  MessagePrimitive: {
    Root: ({ children, className }: { children: ReactNode; className?: string }) => <div className={className}>{children}</div>,
    PartByIndex: () => null,
  },
  ThreadPrimitive: {
    Messages: () => null,
    MessageByIndex: () => null,
  },
}));

vi.mock('./AssistantMeta', () => ({
  AssistantFailureNote: () => null,
  AssistantMeta: () => null,
}));

vi.mock('./ExplorationContent', () => ({
  ExplorationContent: () => null,
}));

vi.mock('./TurnSummaryBar', () => ({
  TurnSummaryBar: () => null,
}));

import { ActivityMessage } from './AgentActivity';

function makeCompactMessage(text: string, status: ThreadMessage['status']): ThreadMessage {
  return {
    id: 'msg-1',
    role: 'assistant',
    createdAt: new Date(1000),
    status,
    content: [{ type: 'text', text }],
    metadata: {
      unstable_state: null,
      unstable_annotations: [],
      unstable_data: [],
      steps: [],
      custom: {
        activityInlineText: text,
        turnStats: { turnId: 't1', startedAt: 1000, isLive: status?.type === 'running', wallClockMs: null, isSummaryAnchor: false },
      },
    },
  } as unknown as ThreadMessage;
}

describe('ActivityMessage streaming markdown', () => {
  it('defers syntax highlighting for an unclosed labeled fence while compact reply is running', async () => {
    const openFence = 'Working:\n\n```ts\nconst answer = 42;';
    currentMessage = makeCompactMessage(openFence, { type: 'running' });

    const { container, rerender } = render(
      <ActivityMessage slice="inline" components={{}} decorations={null} actions={null} />,
    );
    expect(container.querySelector('code')).toHaveTextContent('const answer = 42;');
    expect(container.querySelector('.hljs')).toBeNull();

    // Closing the fence while still running enables highlighting.
    currentMessage = makeCompactMessage(`${openFence}\n\`\`\``, { type: 'running' });
    rerender(<ActivityMessage slice="inline" components={{}} decorations={null} actions={null} />);
    await waitFor(() => {
      expect(container.querySelector('.hljs')).not.toBeNull();
    });

    // Once highlight.js is loaded, a new open fence while running still defers highlighting.
    currentMessage = makeCompactMessage('Next:\n\n```ts\nconst next = 99;', { type: 'running' });
    rerender(<ActivityMessage slice="inline" components={{}} decorations={null} actions={null} />);
    expect(container.querySelector('.hljs')).toBeNull();

    // Completing the message with an unclosed fence also highlights it.
    currentMessage = makeCompactMessage('Next:\n\n```ts\nconst next = 99;', { type: 'complete', reason: 'stop' });
    rerender(<ActivityMessage slice="inline" components={{}} decorations={null} actions={null} />);
    await waitFor(() => {
      expect(container.querySelector('.hljs')).not.toBeNull();
    });
  });
});
