// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { startTransition, Suspense, useLayoutEffect, useState } from 'react';
import { act, render, screen } from '@testing-library/react';
import type { Message, Part, TaskSessionData } from './api';
import { createConvertMessages } from './convertMessages';
import { computeTurnStats, createComputeTurnStats, useTurnStats, type TurnStatsMap } from './turnStats';
import { OcmanRuntimeProvider } from '../components/OcmanRuntimeProvider';
import type { FailedSend } from './failedSends';

const msg = (id: string, role: 'user' | 'assistant'): Message => ({
  id, sessionId: 's', timeCreated: 1000,
  data: { role, ...(role === 'assistant' ? { finish: 'stop', tokens: { input: 10, output: 20 } } : {}) },
});
const part = (messageId: string, data: object): Part => ({ id: messageId, messageId, sessionId: 's', data: JSON.stringify(data) });

describe('fine-grained conversation caches', () => {
  it('does not publish a suspended or subsequently aborted transition to committed subscribers', async () => {
    const compute = createComputeTurnStats();
    const messages = [msg('u', 'user'), msg('a', 'assistant')];
    const initial = compute(messages, [], true);
    const speculative = compute([messages[0], { ...messages[1], data: { ...messages[1].data, tokens: { input: 10, output: 99 } } }], [], false);
    let release!: () => void;
    const pending = new Promise<void>((resolve) => { release = resolve; });
    let update!: (value: TurnStatsMap) => void;
    const attempts = vi.fn();
    const notifications = vi.fn();
    function Probe() {
      const stats = useTurnStats('a');
      useLayoutEffect(() => {
        notifications(stats);
      }, [stats]);
      return <span data-testid="committed-stats">{stats?.tokensOut}:{String(stats?.isLive)}</span>;
    }
    function Gate({ value }: { value: TurnStatsMap }) {
      if (value === speculative) {
        attempts();
        throw pending;
      }
      return null;
    }
    function Harness() {
      const [value, setValue] = useState(initial);
      update = setValue;
      const currentMessages = value === initial ? messages : [messages[0], { ...messages[1], data: { ...messages[1].data, tokens: { input: 10, output: 99 } } }];
      return <Suspense fallback={<span>Suspended</span>}><OcmanRuntimeProvider messages={currentMessages} parts={[]} sessionId="s" canSend={false} sessionStatus={value === initial ? 'busy' : 'done'}><Probe /><Gate value={value} /></OcmanRuntimeProvider></Suspense>;
    }
    render(<Harness />);
    notifications.mockClear();
    await act(async () => { startTransition(() => update(speculative)); });
    expect(attempts).toHaveBeenCalled();
    expect(screen.queryByText('Suspended')).not.toBeInTheDocument();
    expect(screen.getByTestId('committed-stats')).toHaveTextContent('20:true');
    expect(notifications).not.toHaveBeenCalled();

    // An urgent update abandons the speculative render before its promise resolves.
    await act(async () => { update(initial); });
    await act(async () => { release(); await pending; });
    expect(screen.getByTestId('committed-stats')).toHaveTextContent('20:true');
    expect(notifications).not.toHaveBeenCalled();
  });

  it('rechecks downstream prompt-cache context and session lifecycle transitions', () => {
    const compute = createComputeTurnStats();
    const messages = [msg('u', 'user'), msg('a', 'assistant'), msg('v', 'user'), msg('b', 'assistant')];
    messages[1].data.tokens = { input: 10, output: 20, cache: { read: 100 } };
    messages[3].data.tokens = { input: 10, output: 20, cache: { write: 100 } };
    expect(compute(messages, [], true).get('b')?.promptCacheRebuilt).toBe(false);
    expect(compute(messages, [], false).get('b')?.promptCacheRebuilt).toBe(true);
    const updated = [...messages];
    updated[1] = { ...messages[1], data: { ...messages[1].data, tokens: { input: 10, output: 20 } } };
    expect(compute(updated, [], false)).toEqual(computeTurnStats(updated, [], false));
    expect(compute(updated, [], false).get('b')?.promptCacheRebuilt).toBe(false);
    expect(createComputeTurnStats()(messages, [], false).get('a')).not.toBe(compute(messages, [], false).get('a'));
  });

  it('invalidates only messages referencing a changed task, not pending agent or unrelated failures', () => {
    const convert = createConvertMessages();
    const messages = [msg('u', 'user'), msg('a', 'assistant'), msg('b', 'assistant')];
    messages[1].data.agent = 'build';
    const parts = [part('a', { type: 'tool', tool: 'task', state: { input: { task_id: 'ses_child' }, metadata: { ocmanSessionId: 'ocm_child' }, status: 'running' } }), part('b', { type: 'text', text: 'done' })];
    const child = { messages: [], parts: [], status: 'busy' } as unknown as TaskSessionData;
    const first = convert(messages, parts, 'plan', { ocm_child: child });
    const same = convert(messages, parts, 'other', { ocm_child: child, unrelated: child }, '', {});
    expect(same).toBe(first);
    const next = convert(messages, parts, 'other', { ocm_child: { ...child, status: 'done' } }, '', {});
    expect(next[0]).toBe(first[0]);
    expect(next[1]).not.toBe(first[1]);
    expect(next[2]).toBe(first[2]);
    expect(next[1]).toEqual(createConvertMessages()(messages, parts, 'other', { ocm_child: { ...child, status: 'done' } }, '', {} )[1]);
  });

  it('invalidates only the failed user and keeps converter contexts independent', () => {
    const convert = createConvertMessages();
    const other = createConvertMessages();
    const messages = [msg('u', 'user'), msg('a', 'assistant')];
    const failure = { id: 'u', error: 'offline', imagesDropped: true } as FailedSend;
    const first = convert(messages, [], 'plan');
    const failed = convert(messages, [], 'plan', undefined, undefined, { u: failure });
    expect(failed[0]).not.toBe(first[0]);
    expect(failed[1]).toBe(first[1]);
    expect(failed[0].metadata?.custom?.failed).toEqual({ error: 'offline', imagesDropped: true });
    other(messages, [], 'build');
    expect(convert(messages, [], 'plan', undefined, undefined, { u: { ...failure } })).toBe(failed);
    expect(convert(messages, [], 'plan')[0].metadata?.custom?.failed).toBeUndefined();
  });

});
