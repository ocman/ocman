import { describe, it, expect, beforeEach, vi } from 'vitest';
import {
  listFailedSends,
  recordFailedSend,
  removeFailedSend,
  handleFailedSendsStorageEvent,
  subscribeFailedSends,
  type FailedSend,
} from './failedSends';
import { clearFailedSends } from '../test/failedSends';

const SESSION = 'ses_test';

// Lightweight localStorage stub so this suite doesn't depend on jsdom
// (the project intentionally runs vitest without a DOM environment — see
// usePwaInstall.test.ts / linkHardener.test.ts).
function installLocalStorageStub() {
  const data = new Map<string, string>();
  const stub = {
    getItem: (k: string) => (data.has(k) ? data.get(k)! : null),
    setItem: (k: string, v: string) => { data.set(k, String(v)); },
    removeItem: (k: string) => { data.delete(k); },
    clear: () => { data.clear(); },
    key: (i: number) => Array.from(data.keys())[i] ?? null,
    get length() { return data.size; },
  };
  // Plant `window.localStorage`. Both globals are read by the module under
  // test (`typeof window === 'undefined'` short-circuits in node-only
  // environments).
  (globalThis as unknown as { window: unknown }).window = { localStorage: stub };
  return stub;
}

function makeEntry(over: Partial<FailedSend> = {}): FailedSend {
  return {
    id: 'fs-1',
    text: 'hello',
    failedAt: 1000,
    error: 'boom',
    ...over,
  };
}

describe('failedSends storage', () => {
  let storage: ReturnType<typeof installLocalStorageStub>;
  beforeEach(() => {
    storage = installLocalStorageStub();
    for (const sessionId of [SESSION, 's1', 's2']) clearFailedSends(sessionId);
  });

  it('loads existing persisted failures when there is no live entry', () => {
    storage.setItem('ocman.failedSends.v1', JSON.stringify({ cold: [makeEntry()] }));
    expect(listFailedSends('cold')).toEqual([makeEntry()]);
  });

  it('does not resurrect a dismissed failure when removal cannot persist', () => {
    recordFailedSend(SESSION, makeEntry());
    const write = vi.spyOn(storage, 'setItem').mockImplementation(() => { throw new Error('storage full'); });
    try {
      removeFailedSend(SESSION, 'fs-1');
      expect(listFailedSends(SESSION)).toEqual([]);
      expect(JSON.parse(storage.getItem('ocman.failedSends.v1')!)[SESSION]).toHaveLength(1);
    } finally {
      write.mockRestore();
    }
  });

  it('never erases a failure another tab persisted', () => {
    recordFailedSend(SESSION, makeEntry({ id: 'a' }));
    removeFailedSend(SESSION, 'a');
    // Another tab writes its own failure for the same session.
    storage.setItem('ocman.failedSends.v1', JSON.stringify({ [SESSION]: [makeEntry({ id: 'b', failedAt: 2 })] }));
    expect(listFailedSends(SESSION).map((e) => e.id)).toEqual(['b']);
    recordFailedSend(SESSION, makeEntry({ id: 'c', failedAt: 3 }));
    expect(JSON.parse(storage.getItem('ocman.failedSends.v1')!)[SESSION].map((e: FailedSend) => e.id)).toEqual(['b', 'c']);
    removeFailedSend(SESSION, 'c');
    expect(JSON.parse(storage.getItem('ocman.failedSends.v1')!)[SESSION].map((e: FailedSend) => e.id)).toEqual(['b']);
  });

  it('keeps an unpersisted failure when storage is unavailable', () => {
    const write = vi.spyOn(storage, 'setItem').mockImplementation(() => { throw new Error('storage full'); });
    try {
      recordFailedSend(SESSION, makeEntry({ id: 'a' }));
    } finally {
      write.mockRestore();
    }
    expect(listFailedSends(SESSION).map((e) => e.id)).toEqual(['a']);
  });

  it('notifies subscribers about another tab\'s changes', () => {
    const seen: string[] = [];
    const unsubscribe = subscribeFailedSends((id) => seen.push(id));
    try {
      const event = new Event('storage') as Event & { key: string; oldValue: string | null; newValue: string };
      Object.assign(event, { key: 'ocman.failedSends.v1', oldValue: null, newValue: JSON.stringify({ other: [makeEntry()] }) });
      handleFailedSendsStorageEvent(event);
      expect(seen).toContain('other');
    } finally {
      unsubscribe();
    }
  });

  it('caps persisted images but retains the full payload in memory', () => {
    // Build a >4MB data URL by repeating a chunk.
    const big = 'a'.repeat(5 * 1024 * 1024);
    const images = [{ url: `data:image/png;base64,${big}`, mime: 'image/png' }];
    recordFailedSend(SESSION, makeEntry({ images }));
    const list = listFailedSends(SESSION);
    expect(list).toHaveLength(1);
    expect(list[0].images).toEqual(images);
    expect(list[0].imagesDropped).toBeUndefined();
    expect(list[0].text).toBe('hello');
    const persisted = JSON.parse(storage.getItem('ocman.failedSends.v1')!)[SESSION][0];
    expect(persisted.images).toBeUndefined();
    expect(persisted.imagesDropped).toBe(true);
  });

  it('survives malformed json in storage', () => {
    storage.setItem('ocman.failedSends.v1', 'not json');
    expect(listFailedSends(SESSION)).toEqual([]);
    // And a subsequent record should still write cleanly.
    recordFailedSend(SESSION, makeEntry());
    expect(listFailedSends(SESSION)).toHaveLength(1);
  });

});
