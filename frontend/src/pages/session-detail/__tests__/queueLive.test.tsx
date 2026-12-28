// @vitest-environment jsdom
//
// #58 regression: the compact queued-message list must update LIVE from
// the ocman.queue.updated broadcast — enqueue/drain/reorder — without a
// page refresh.

import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { act, fireEvent, waitFor, within } from '@testing-library/react';
import {
  renderSessionPage,
  makeSessionDetail,
  makeSession,
  flushPromises,
} from './harness';
import { __handleQueueUpdatedForTests, __resetForTests } from '../../../lib/useGlobalEvents';
import type { QueuedMessage } from '../../../lib/api';

const SID = 'sess_q';

function q(id: string, text: string): QueuedMessage {
  return { id, text, hasImages: false, createdAt: 1 };
}

beforeEach(() => __resetForTests());
afterEach(() => __resetForTests());

describe('queued-message list live updates (#58)', () => {
  it('shows a Cmd+Enter submission without waiting for an SSE echo', async () => {
    const detail = makeSessionDetail(makeSession({ id: SID, status: 'busy' }));
    const queuedMessages = vi.fn()
      .mockResolvedValueOnce([])
      .mockResolvedValue([q('a', 'follow up')]);
    const handle = renderSessionPage({
      sessionId: SID,
      detail,
      apiOverrides: { queuedMessages },
    });
    await flushPromises();

    const input = await waitFor(() => within(handle.result.container).getByRole('textbox'));
    fireEvent.input(input, { target: { value: 'follow up' } });
    fireEvent.keyDown(input, { key: 'Enter', metaKey: true });

    await waitFor(() => {
      expect(within(handle.result.container).getByText('follow up')).toBeTruthy();
    });
    expect(handle.store.sendMessage).toHaveBeenCalledWith(
      SID, 'follow up', undefined, expect.anything(), expect.anything(), undefined, 'opencode', true, undefined, expect.any(String),
    );
  }, 15_000);

  it('ignores broadcasts for a different session', async () => {
    const detail = makeSessionDetail(makeSession({ id: SID }));
    const queuedMessages = vi.fn().mockResolvedValue([q('a', 'mine')]);
    const handle = renderSessionPage({ sessionId: SID, detail, apiOverrides: { queuedMessages } });
    await flushPromises();

    await waitFor(() =>
      expect(handle.result.container.querySelector('[data-testid="queued-messages"]')).not.toBeNull(),
    );
    const callsBefore = queuedMessages.mock.calls.length;

    await act(async () => {
      __handleQueueUpdatedForTests(JSON.stringify({ sessionID: 'other-session' }));
      await flushPromises();
    });

    // No refetch triggered for an unrelated session.
    expect(queuedMessages.mock.calls.length).toBe(callsBefore);
  });
});
