// @vitest-environment jsdom
import { render } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { ReadingWindowCommit } from './ReadingWindowCommit';
import { ReadingWindowContext } from './readingWindowContext';

const runtime = vi.hoisted(() => ({ thread: { messages: [{ id: 'tail' }] } }));
vi.mock('@assistant-ui/react', () => ({ useAuiState: (select: (state: typeof runtime) => boolean) => select(runtime) }));

it('acknowledges the committed window even if the fetched anchor itself is filtered out', () => {
  const tree = (ids: string[]) => <ReadingWindowContext.Provider value={{
    source: ids.map(id => ({ id, sessionId: 'session', timeCreated: 0, data: { role: 'user' } })),
    converted: [{ id: 'older', role: 'user', content: 'Context' }],
  }}><ReadingWindowCommit messageId="anchor" /></ReadingWindowContext.Provider>;
  const view = render(tree(['anchor', 'older']));
  const marker = () => view.container.querySelector('[data-reading-window="anchor"]');
  expect(marker()).toBeNull();
  runtime.thread.messages = [{ id: 'older' }];
  view.rerender(tree(['older']));
  expect(marker()).toBeNull();
  view.rerender(tree(['anchor', 'older']));
  expect(marker()).toHaveAttribute('hidden');
});
