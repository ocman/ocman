// @vitest-environment jsdom
import { render, renderHook, screen } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { useSessionLaunchTimeline } from './useSessionLaunchTimeline';
import { useBackendConversationDrafts } from '../../lib/backendConversationDrafts';
import type { Message } from '../../lib/api.types';
import { AssistantThread } from '../../components/AssistantThread';
import { ConversationLaunchContext } from '../../components/assistant/ConversationLaunchContext';
import { OcmanRuntimeProvider } from '../../components/OcmanRuntimeProvider';
import { reduceConversation } from '../../lib/conversation/conversationReducer';
import type { OceEvent } from '../../lib/conversation/events';
import { initialSessionView } from '../../lib/sessionViewTypes';

vi.mock('../../lib/api.requests', () => ({
  fetchJSON: vi.fn(async (url: string) => {
    if (url === '/api/capabilities') return { platforms: [] };
    if (url === '/api/settings/link-preview-rules') return { rules: [] };
    return [];
  }),
  postJSON: vi.fn(),
}));
const id = 'ocm_01234567-89ab-4cde-8fab-0123456789ab';
const messages: Message[] = [{ id: 'first', sessionId: id, timeCreated: 200, data: { role: 'user' } }];
const parts = [{ id: 'text', sessionId: id, messageId: 'first', data: { type: 'text', text: 'Prompt' } }];

beforeEach(() => useBackendConversationDrafts.setState({ drafts: { [id]: { id,
  metadata: { draftId: id, directory: '/repo' }, phase: 'ready', createdAt: 50, submittedAt: 100,
  steps: { prompt: 'done' }, request: { directory: '/repo', prompt: 'Prompt' },
} } }));

it('never attaches setup to a later page of history or an empty user header', () => {
  const { result, rerender } = renderHook(({ hasMore, visibleParts }) => useSessionLaunchTimeline(id, messages, visibleParts, hasMore),
    { initialProps: { hasMore: true, visibleParts: parts } });
  expect(result.current?.context).toBeNull();
  expect(result.current?.empty).toBeNull();
  rerender({ hasMore: false, visibleParts: [] });
  expect(result.current?.context).toBeNull();
  expect(result.current?.empty).not.toBeNull();
  rerender({ hasMore: false, visibleParts: parts });
  expect(result.current?.empty).toBeNull();
  expect(result.current?.context?.messageId).toBe('first');
});

it('keeps the first prompt and setup above a reply when the prompt header arrives late', () => {
  const provisionalPart = { ...parts[0], data: { ...parts[0].data, time: { start: 400, created: 400 } } };
  const events: OceEvent[] = [
    { type: 'message.upserted', message: { id: 'reply', sessionId: id, timeCreated: 300, data: { role: 'assistant' } } },
    { type: 'part.upserted', final: false, part: { id: 'answer', sessionId: id, messageId: 'reply', data: { type: 'text', text: 'Assistant reply' } } },
    { type: 'part.upserted', final: false, part: provisionalPart },
    { type: 'message.upserted', message: messages[0] },
  ];
  const envelopes = events.map((event, index) => ({ v: 1 as const, epoch: 'e', seq: index + 1, sessionId: id,
    platform: 'opencode', at: 400, durability: 'live' as const, event }));
  const streaming = reduceConversation(initialSessionView(id), envelopes.slice(0, 2));
  const withPrompt = reduceConversation(streaming, envelopes.slice(2));
  function Conversation({ view }: { view: typeof streaming }) {
    const launch = useSessionLaunchTimeline(id, view.messages, view.parts, false);
    return <OcmanRuntimeProvider sessionId={id} messages={view.messages} parts={view.parts} canSend={false} sessionStatus="busy">
      <ConversationLaunchContext.Provider value={launch?.context ?? null}>
        <AssistantThread empty={launch?.empty} />
      </ConversationLaunchContext.Provider>
    </OcmanRuntimeProvider>;
  }
  const assertOrder = () => {
    const prompt = screen.getByText('Prompt');
    const setup = screen.getByText('Setup ocman session');
    const reply = screen.getByText('Assistant reply');
    expect(prompt.compareDocumentPosition(setup)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
    expect(setup.compareDocumentPosition(reply)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  };
  const view = render(<Conversation view={streaming} />);
  assertOrder();
  view.rerender(<Conversation view={withPrompt} />);
  assertOrder();
});
