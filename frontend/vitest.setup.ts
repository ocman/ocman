// Shared state isolation applies to both Node and jsdom tests. Only jsdom
// tests load DOM matchers and React Testing Library.
import './test/broadcastChannel';
import { installLazyIndexedDb } from './test/lazyIndexedDb';
import { closeDraftDbForTests } from './src/lib/draftDb';
import { queryClient } from './src/lib/queryClient';
import defaultKeybindings from '../internal/keybindings/defaults.json';

import { afterEach, beforeEach } from 'vitest';

const lazyIndexedDb = installLazyIndexedDb();

// Component tests start with the same catalog the backend serves. Loader tests
// remove this cached value to exercise real pending/error/request behavior.
beforeEach(() => {
  queryClient.setQueryData(['keybindings'], defaultKeybindings);
});

// A static import would load the DOM dependency graph even for pure Node tests.
const cleanup = typeof document === 'undefined'
  ? undefined
  : (await import('./test/setupDom')).cleanup;

// jsdom ships no ResizeObserver, which anything measuring its own box (React
// Flow, xterm) constructs on mount. A no-op observer is enough: jsdom never
// lays out, so a real one would only ever report zeroes.
if (!('ResizeObserver' in globalThis)) {
  Object.defineProperty(globalThis, 'ResizeObserver', {
    configurable: true,
    value: class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  });
}

// Keep DOM cleanup before shared state resets so unmount effects finish first.
afterEach(() => {
  cleanup?.();
  // Remove any DOM nodes appended directly to document.body outside RTL so
  // shared jsdom workers cannot leak focusable elements into later tests.
  if (typeof document !== 'undefined') document.body.innerHTML = '';
  // Each test gets an empty draft database; module memory is reset by the tests that use it.
  closeDraftDbForTests();
  // The app-wide session cache (lib/sessionsCache) starts empty per test.
  queryClient.clear();
  lazyIndexedDb.reset();
});
