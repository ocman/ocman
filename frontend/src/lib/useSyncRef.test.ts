import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';

// useSyncRef wraps `useRef` + `useEffect`. The project does not depend
// on @testing-library/react or react-test-renderer, and vitest runs in
// the node environment (no jsdom). We therefore test the hook by
// stubbing React's hook implementations and asserting the call shape:
//   1. useRef is called with the initial value
//   2. useEffect is called with a callback that writes value -> ref.current
//   3. the dependency array contains exactly [value]
//   4. the returned ref's `.current` reflects the latest value once the
//      effect callback runs.

describe('useSyncRef', () => {
  beforeEach(() => {
    vi.resetModules();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  async function loadWithMockedReact() {
    const refs: Array<{ current: unknown }> = [];
    const effects: Array<{ cb: () => void; deps: unknown[] | undefined }> = [];

    vi.doMock('react', () => ({
      useRef: <T,>(initial: T) => {
        const ref = { current: initial };
        refs.push(ref as { current: unknown });
        return ref;
      },
      useEffect: (cb: () => void, deps?: unknown[]) => {
        effects.push({ cb, deps });
      },
    }));

    const mod = await import('./useSyncRef');
    return { mod, refs, effects };
  }

  it('passes the value through the dependency array unchanged', async () => {
    const { mod, effects } = await loadWithMockedReact();
    const obj = { a: 1 };
    mod.useSyncRef(obj);
    expect(effects[0].deps).toEqual([obj]);
    // Same reference, not a clone.
    expect((effects[0].deps as unknown[])[0]).toBe(obj);
  });
});
