// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import { act, screen, waitFor, within } from '@testing-library/react';
import { makeSession, makeSessionDetail, renderSessionPage } from './harness';

beforeEach(() => {
  Element.prototype.scrollIntoView = vi.fn();
  Element.prototype.scrollTo = vi.fn();
});

it('updates a workflow agent badge while the parent stays settled', async () => {
  const parent = makeSession({ id: 'parent', status: 'done' });
  const child = makeSession({ id: 'ocm_a', parentId: parent.id, title: 'find:a', status: 'busy' });
  const message = { id: 'm', sessionId: parent.id, timeCreated: Date.now(), data: { role: 'assistant' } };
  const part = { id: 'p', messageId: message.id, sessionId: parent.id, timeCreated: Date.now(), data: {
    type: 'tool', tool: 'workflow', callID: 'call', state: {
      status: 'completed', input: { script: 'x' }, output: 'launched',
      metadata: { workflowAgents: [{ label: 'find:a', phase: 'Find', ocmanSessionId: child.id }] },
    },
  } };
  const page = renderSessionPage({
    sessionId: parent.id, realAssistantThread: true,
    detail: makeSessionDetail(parent, { sessionTree: [parent, child], messages: [message], parts: [part], totalMessages: 1 }),
  });
  const agents = within(await screen.findByRole('region', { name: 'Workflow agents' }));
  expect(agents.getByLabelText('Session status: Busy')).toBeInTheDocument();
  await waitFor(() => expect(page.sse()).toBeDefined());
  act(() => {
    page.sse()!.open();
    page.sse()!.emitOce({ type: 'child.status', childId: child.id, status: 'done' });
  });
  await waitFor(() => expect(agents.getByLabelText('Session status: Done')).toBeInTheDocument());
});
