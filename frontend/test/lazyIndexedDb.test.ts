import { describe, expect, it, vi } from 'vitest';
import { installLazyIndexedDb } from './lazyIndexedDb';

describe('installLazyIndexedDb', () => {
  it('defers loading fake-indexeddb until an IDB global is accessed', () => {
    const target: Record<string, unknown> = {};
    class FakeFactory {
      id = Math.random();
    }
    const loadModule = vi.fn(() => ({
      IDBFactory: FakeFactory as unknown as new () => IDBFactory,
      IDBObjectStore: class FakeStore {},
      IDBDatabase: class FakeDb {},
    }));

    const handle = installLazyIndexedDb(target, loadModule);
    expect(handle.isLoaded()).toBe(false);
    expect(loadModule).not.toHaveBeenCalled();

    // Resetting before any access stays a no-op and never loads the module.
    handle.reset();
    expect(loadModule).not.toHaveBeenCalled();

    // Accessing any IDB global materializes all of them once.
    expect(target.IDBObjectStore).toBeDefined();
    expect(loadModule).toHaveBeenCalledTimes(1);
    expect(handle.isLoaded()).toBe(true);

    const firstInstance = target.indexedDB;
    expect(firstInstance).toBeInstanceOf(FakeFactory);

    // Subsequent resets replace indexedDB with a fresh IDBFactory instance.
    handle.reset();
    expect(target.indexedDB).toBeInstanceOf(FakeFactory);
    expect(target.indexedDB).not.toBe(firstInstance);
    expect(loadModule).toHaveBeenCalledTimes(1);
  });

  it('allows stubbing indexedDB without loading fake-indexeddb', () => {
    const target: Record<string, unknown> = {};
    const loadModule = vi.fn();

    installLazyIndexedDb(target, loadModule);
    target.indexedDB = undefined;

    expect(target.indexedDB).toBeUndefined();
    expect(loadModule).not.toHaveBeenCalled();
  });
});
