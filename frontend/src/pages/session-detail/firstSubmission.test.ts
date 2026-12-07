// @vitest-environment jsdom
import { beforeEach, expect, it, vi } from 'vitest';
import { act, renderHook, waitFor } from '@testing-library/react';
import { discardFirstSubmission, getFirstSubmission, reconcileFirstSubmission, startFirstSubmission, useFirstSubmission, useSessionFirstSubmission } from './firstSubmission';
import { claimDraftStart, persistDraftStart, readDraftStart } from '../../lib/draftStartClaims';
const stored = vi.hoisted(() => new Map<string, import('../../lib/draftStartClaims').DraftStart>());
vi.mock('../../lib/draftStartClaims', () => ({
  readDraftStart: vi.fn(async (id: string) => stored.get(id)),
  persistDraftStart: vi.fn(async (id: string, record: import('../../lib/draftStartClaims').DraftStart) => {
    const current = stored.get(id);
    if (current && (current.attemptId !== record.attemptId || current.deliveryState === 'done')) return current;
    stored.set(id, record);
    return record;
  }),
  claimDraftStart: vi.fn(async (id: string, record: import('../../lib/draftStartClaims').DraftStart) => {
    const current = stored.get(id);
    if (current && !current.error) return { claimed: false, start: current };
    stored.set(id, record);
    return { claimed: true, start: record };
  }),
}));

beforeEach(() => { localStorage.clear(); stored.clear(); useFirstSubmission.setState({ entries: {}, ready: {} }); });

it('never executes before the durable claim succeeds, retaining a deliberate retry after failure', async () => {
  vi.mocked(claimDraftStart).mockRejectedValueOnce(new Error('reservation failed'));
  const execute = vi.fn(async () => {});
  await startFirstSubmission('failed-reservation', 'payload', execute);
  expect(execute).not.toHaveBeenCalled();
  expect(getFirstSubmission('failed-reservation')).toMatchObject({ pending: false, error: expect.stringContaining('reservation failed') });
  await startFirstSubmission('failed-reservation', 'payload', execute);
  await waitFor(() => expect(execute).toHaveBeenCalledTimes(1));
});

it('repairs a completed delivery receipt without executing its payload again', async () => {
  vi.mocked(persistDraftStart).mockRejectedValueOnce(new Error('quota'));
  const execute = vi.fn(async () => {});
  await startFirstSubmission('done-write-error', 'payload', execute);
  await waitFor(() => expect(getFirstSubmission('done-write-error')).toMatchObject({ pending: true, persistenceError: 'quota' }));
  expect(stored.get('first-delivery:done-write-error')?.deliveryState).toBe('pending');
  await reconcileFirstSubmission('done-write-error');
  expect(stored.get('first-delivery:done-write-error')?.deliveryState).toBe('done');
  expect(getFirstSubmission('done-write-error')).toBeUndefined();
  expect(execute).toHaveBeenCalledTimes(1);
});

it('immediately retries a known failure without discarding its retained execution after a failed terminal write', async () => {
  const execute = vi.fn().mockRejectedValueOnce(new Error('delivery failed')).mockResolvedValueOnce(undefined);
  vi.mocked(persistDraftStart).mockRejectedValueOnce(new Error('terminal write failed'));
  await startFirstSubmission('immediate-retry', 'payload', execute);
  await waitFor(() => expect(getFirstSubmission('immediate-retry')?.error).toBe('delivery failed'));
  expect(stored.get('first-delivery:immediate-retry')?.deliveryState).toBe('pending');
  await startFirstSubmission('immediate-retry', 'payload', execute);
  await waitFor(() => expect(execute).toHaveBeenCalledTimes(2));
  await waitFor(() => expect(getFirstSubmission('immediate-retry')).toBeUndefined());
});

it('does not adopt an old failure when terminal repair returns a newer pending attempt', async () => {
  const old = { version: 0, text: 'old', attemptId: 'old-repair', deliveryState: 'pending' as const };
  stored.set('first-delivery:stale-repair', old);
  const newer = { ...old, attemptId: 'new-repair', text: 'new' };
  vi.mocked(persistDraftStart).mockImplementationOnce(async (id) => { stored.set(id, newer); return newer; });
  await reconcileFirstSubmission('stale-repair', { ...old, deliveryState: 'failed', error: 'old failure' });
  expect(getFirstSubmission('stale-repair')).toMatchObject({ pending: true, text: 'new' });
});

it('does not let a delayed old read replace a newly claimed live attempt', async () => {
  const old = { version: 0, text: 'old', attemptId: 'delayed-old', deliveryState: 'failed' as const, error: 'old failure' };
  stored.set('first-delivery:delayed-read', old);
  let finishRead!: (record: typeof old) => void;
  vi.mocked(readDraftStart).mockImplementationOnce(() => new Promise((resolve) => { finishRead = resolve; }));
  const reconciliation = reconcileFirstSubmission('delayed-read');
  let finishDelivery!: () => void;
  const delivery = new Promise<void>((resolve) => { finishDelivery = resolve; });
  await startFirstSubmission('delayed-read', 'new', () => delivery);
  finishRead(old);
  await reconciliation;
  expect(getFirstSubmission('delayed-read')).toMatchObject({ pending: true, text: 'new' });
  finishDelivery();
  await waitFor(() => expect(getFirstSubmission('delayed-read')).toBeUndefined());
});

it('keeps an orphaned pending delivery blocked until explicit release without replay', async () => {
  stored.set('first-delivery:orphan', { version: 0, text: 'unknown payload', attemptId: 'orphan', deliveryOwner: 'closed-tab', deliveryState: 'pending' });
  await reconcileFirstSubmission('orphan');
  await waitFor(() => expect(getFirstSubmission('orphan')?.error).toContain('outcome is unknown'), { timeout: 2500 });
  expect(getFirstSubmission('orphan')?.pending).toBe(true);
  await reconcileFirstSubmission('orphan');
  expect(getFirstSubmission('orphan')?.error).toContain('outcome is unknown');
  await discardFirstSubmission('orphan');
  expect(getFirstSubmission('orphan')).toBeUndefined();
  expect(stored.get('first-delivery:orphan')?.deliveryState).toBe('done');
});

it('treats an outcome lost before it was stored as unknown after reload, never as done', async () => {
  const pending = { version: 0, text: 'payload', attemptId: 'reload-terminal', deliveryOwner: 'reloaded-tab', deliveryState: 'pending' as const };
  stored.set('first-delivery:reload-terminal', pending);
  await reconcileFirstSubmission('reload-terminal');
  expect(getFirstSubmission('reload-terminal')?.pending).toBe(true);
  await waitFor(() => expect(getFirstSubmission('reload-terminal')?.error).toContain('outcome is unknown'), { timeout: 2500 });
  expect(stored.get('first-delivery:reload-terminal')?.deliveryState).toBe('pending');
});

it('fails closed on a hydration error and recovers after a successful read', async () => {
  vi.mocked(readDraftStart).mockRejectedValueOnce(new Error('record unavailable'));
  const { result } = renderHook(() => useSessionFirstSubmission('read-error'));
  await waitFor(() => expect(result.current).toMatchObject({ pending: true, error: 'record unavailable' }));
  await reconcileFirstSubmission('read-error');
  await waitFor(() => expect(result.current).toBeUndefined());
  await discardFirstSubmission('no-record');
  expect(getFirstSubmission('no-record')).toBeUndefined();
});

it('preserves an executing delivery when a receipt read fails', async () => {
  let finish!: () => void;
  const delivery = new Promise<void>((resolve) => { finish = resolve; });
  const execute = () => delivery;
  await startFirstSubmission('active-read-error', 'owned payload', execute);
  vi.mocked(readDraftStart).mockRejectedValueOnce(new Error('read failed'));
  const { result } = renderHook(() => useSessionFirstSubmission('active-read-error'));
  await waitFor(() => expect(result.current?.error).toBe('read failed'));
  expect(result.current).toMatchObject({ pending: true, text: 'owned payload', execute });
  expect(result.current?.canRelease).toBe(false);
  finish();
  await waitFor(() => expect(getFirstSubmission('active-read-error')).toBeUndefined());
});

it('does not let a rejected old read overwrite a newly executing delivery', async () => {
  let reject!: (error: Error) => void;
  vi.mocked(readDraftStart).mockImplementationOnce(() => new Promise((_resolve, fail) => { reject = fail; }));
  const { result } = renderHook(() => useSessionFirstSubmission('stale-read-error'));
  let finish!: () => void;
  const delivery = new Promise<void>((resolve) => { finish = resolve; });
  const execute = () => delivery;
  await act(async () => startFirstSubmission('stale-read-error', 'new payload', execute));
  await act(async () => reject(new Error('old read failed')));
  expect(result.current).toMatchObject({ pending: true, text: 'new payload', execute });
  expect(result.current?.canRelease).toBe(false);
  expect(result.current?.error).toBeUndefined();
  finish();
  await waitFor(() => expect(getFirstSubmission('stale-read-error')).toBeUndefined());
});

it('shares the first-delivery lock with an independent tab before completion navigation', async () => {
  let finish!: () => void;
  const delivery = new Promise<void>((resolve) => { finish = resolve; });
  await startFirstSubmission('peer-child', 'first message', () => delivery);
  vi.resetModules();
  const peer = await import('./firstSubmission');
  await peer.reconcileFirstSubmission('peer-child');
  expect(peer.useFirstSubmission.getState().entries['peer-child']?.pending).toBe(true);
  finish();
  await waitFor(() => expect(useFirstSubmission.getState().entries['peer-child']).toBeUndefined());
  window.dispatchEvent(new StorageEvent('storage', { key: 'ocman.firstSubmission.v1:peer-child', newValue: null }));
  await waitFor(() => expect(peer.useFirstSubmission.getState().entries['peer-child']).toBeUndefined());
});
