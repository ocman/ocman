import { expect, it } from 'vitest';
import { closeDraftDbForTests, transact } from './draftDb';

it('does not reuse a database that was still opening when the previous test ended', async () => {
  const previous = indexedDB;
  void transact(['texts'], 'readwrite', tx => { tx.put('texts', 'draft', 'old'); });
  closeDraftDbForTests();
  Object.defineProperty(globalThis, 'indexedDB', { configurable: true, writable: true, value: new (previous.constructor as new () => IDBFactory)() });
  // Outlasts the abandoned open.
  await new Promise(resolve => setTimeout(resolve, 20));
  expect(await transact(['texts'], 'readonly', tx => tx.get('texts', 'draft'))).toBeUndefined();
  expect((await previous.databases()).length).toBe(1);
});
