// @vitest-environment jsdom

import { act, render } from '@testing-library/react';
import { useContext, type ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Message, Part } from '../lib/api';
import { A2UIActionContext } from '../lib/a2uiActionContext';
import type { A2UIAction } from '../lib/a2ui';

const { sendMessage } = vi.hoisted(() => ({ sendMessage: vi.fn().mockResolvedValue(undefined) }));

let runtimeMessages: Array<{ content: unknown }> = [];

vi.mock('@assistant-ui/react', () => ({
  useAuiState: (selector: (state: { thread: { messages: typeof runtimeMessages } }) => unknown) => selector({ thread: { messages: runtimeMessages } }),
  AssistantRuntimeProvider: ({ children }: { children: ReactNode }) => children,
  useExternalStoreRuntime: (store: { messages: Array<{ content: unknown }>; isRunning: boolean }) => {
    runtimeMessages = store.messages;
    return {};
  },
}));

vi.mock('../lib/apiStore', () => ({
  useApiStore: (selector: (state: { sendMessage: ReturnType<typeof vi.fn> }) => unknown) => selector({ sendMessage }),
}));

vi.mock('../lib/uiStore', () => ({
  useUiStore: (selector: (state: { showReasoning: boolean }) => unknown) => selector({ showReasoning: true }),
}));

import { OcmanRuntimeProvider } from './OcmanRuntimeProvider';
import { MarkdownContent } from './assistant/MarkdownText';
import { LiveReasoningContext } from './assistant/liveReasoningContext';

afterEach(() => {
  vi.useRealTimers();
  sendMessage.mockClear();
});

describe('A2UI action delivery', () => {
  it('uses the owning compound platform and session, and disables delivery when disconnected', async () => {
    let context!: React.ContextType<typeof A2UIActionContext>;
    function Probe() { context = useContext(A2UIActionContext); return null; }
    const view = (canSend: boolean, sessionId = 'first') => <OcmanRuntimeProvider messages={[]} parts={[]} sessionId={sessionId} platformId="r-machine:agent" canSend={canSend}><Probe /></OcmanRuntimeProvider>;
    const action: A2UIAction = { action: { name: 'inspect', surfaceId: 'result', sourceComponentId: 'button', timestamp: '2026-10-30T00:00:00Z', context: { job: 'Backend' } } };
    const { rerender } = render(view(true));
    expect(context.scope).toBe('r-machine:agent:first');
    await act(async () => { await context.send!(action); });
    expect(sendMessage).toHaveBeenCalledExactlyOnceWith('first', `A2UI user response:\n${JSON.stringify(action)}`, undefined, undefined, undefined, undefined, 'r-machine:agent');
    rerender(view(false));
    expect(context.send).toBeUndefined();
    rerender(view(true, 'second'));
    expect(context.scope).toBe('r-machine:agent:second');
    await act(async () => { await context.send!(action); });
    expect(sendMessage).toHaveBeenLastCalledWith('second', expect.any(String), undefined, undefined, undefined, undefined, 'r-machine:agent');
  });

  it('does not infer an owner when the platform is missing', () => {
    function Probe() { expect(useContext(A2UIActionContext).send).toBeUndefined(); return null; }
    render(<OcmanRuntimeProvider messages={[]} parts={[]} sessionId="s" canSend><Probe /></OcmanRuntimeProvider>);
  });
});

describe('OcmanRuntimeProvider reasoning timer', () => {
  it('updates active reasoning elapsed time in a leaf component without rebuilding the runtime store', () => {
    vi.useFakeTimers();
    vi.setSystemTime(8800);
    const messages: Message[] = [{
      id: 'm1',
      sessionId: 's1',
      timeCreated: 1000,
      data: { role: 'assistant' },
    }];
    const parts: Part[] = [{
      id: 'p1',
      messageId: 'm1',
      sessionId: 's1',
      data: { type: 'reasoning', text: 'working', time: { start: 1000 } },
    }];

    render(
      <OcmanRuntimeProvider messages={messages} parts={parts} sessionId="s1" canSend={false}>
        <div />
      </OcmanRuntimeProvider>,
    );
    const initialMessages = runtimeMessages;
    expect(initialMessages[0].content).toBe('> **Thinking:** working · @since:1000');

    const { container } = render(
      <LiveReasoningContext.Provider value={true}>
        <MarkdownContent text={initialMessages[0].content as string} />
      </LiveReasoningContext.Provider>,
    );
    expect(container.querySelector('.oc-reasoning-duration')).toHaveTextContent('· 7.8s');

    act(() => vi.advanceTimersByTime(1000));
    expect(runtimeMessages).toBe(initialMessages);
    expect(container.querySelector('.oc-reasoning-duration')).toHaveTextContent('· 8.8s');

    // Shared Markdown surfaces without LiveReasoningContext preserve literal text.
    const plain = render(<MarkdownContent text="> **Thinking:** literal · @since:1000" />);
    expect(plain.container.querySelector('.oc-reasoning-duration')).toBeNull();
    expect(plain.container).toHaveTextContent('literal · @since:1000');
  });
});
