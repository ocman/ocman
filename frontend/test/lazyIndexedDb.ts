import { createRequire } from 'node:module';

const IDB_GLOBALS = [
  'indexedDB',
  'IDBCursor',
  'IDBCursorWithValue',
  'IDBDatabase',
  'IDBFactory',
  'IDBIndex',
  'IDBKeyRange',
  'IDBObjectStore',
  'IDBOpenDBRequest',
  'IDBRequest',
  'IDBTransaction',
  'IDBVersionChangeEvent',
] as const;

type FakeIndexedDbModule = {
  IDBFactory: new () => IDBFactory;
  [key: string]: unknown;
};

export interface LazyIndexedDbHandle {
  isLoaded(): boolean;
  reset(): void;
}

const require = createRequire(import.meta.url);

/**
 * Installs lazy getters for the IndexedDB globals on `target` so tests that
 * never touch IndexedDB skip importing `fake-indexeddb` (~140ms per isolated
 * worker). Any read of an IndexedDB global materializes all globals once.
 */
export function installLazyIndexedDb(
  target: Record<string, unknown> = globalThis as Record<string, unknown>,
  loadModule: () => FakeIndexedDbModule = () => require('fake-indexeddb') as FakeIndexedDbModule,
): LazyIndexedDbHandle {
  let factory: (new () => IDBFactory) | undefined;

  const materialize = () => {
    if (factory) return;
    const mod = loadModule();
    factory = mod.IDBFactory;
    for (const name of IDB_GLOBALS) {
      const value = name === 'indexedDB' ? new factory() : mod[name];
      Object.defineProperty(target, name, {
        configurable: true,
        enumerable: true,
        writable: true,
        value,
      });
    }
  };

  for (const name of IDB_GLOBALS) {
    Object.defineProperty(target, name, {
      configurable: true,
      enumerable: true,
      get() {
        materialize();
        return target[name];
      },
      set(value: unknown) {
        Object.defineProperty(target, name, {
          configurable: true,
          enumerable: true,
          writable: true,
          value,
        });
      },
    });
  }

  return {
    isLoaded: () => factory !== undefined,
    reset() {
      if (!factory) return;
      Object.defineProperty(target, 'indexedDB', {
        configurable: true,
        enumerable: true,
        writable: true,
        value: new factory(),
      });
    },
  };
}
