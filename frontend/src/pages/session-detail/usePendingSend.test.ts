// @vitest-environment jsdom
//
// Tests for `usePendingSend` — the small state slot that holds an
// optimistic user send (text + images) outside the SessionView's
// `messages[]`. Architecture §"The composer / optimistic send".
//
// Replaces the legacy `temp-<ts>` id system + reparentTempParts +
// id-prefix filtering with one rule: the bubble is visible while
// `pending` is set, and cleared when a server `message.created`
// lands for a user message we don't yet have.

import { describe, it, expect, afterEach, vi } from 'vitest';
import { renderHook, act } from '@testing-library/react';
import {
  usePendingSend,
} from './usePendingSend';

const SID = 'sess-1';

afterEach(() => {
  vi.useRealTimers();
});


describe('usePendingSend — basic lifecycle', () => {

  it('does not apply a late command failure to a newer prompt', () => {
    const { result } = renderHook(() => usePendingSend(SID));
    act(() => result.current.begin('/compact', undefined, { id: 'command' }));
    act(() => result.current.begin('follow-up', undefined, { id: 'prompt' }));
    act(() => result.current.fail('Session is busy', 'command'));
    expect(result.current.pending?.text).toBe('follow-up');
    expect(result.current.pending?.error).toBeUndefined();
    act(() => result.current.fail('Network down', 'prompt'));
    expect(result.current.pending?.error).toBe('Network down');
  });
});

describe('usePendingSend — session reset', () => {
  it('clears pending when the session id changes', () => {
    const { result, rerender } = renderHook(
      ({ id }: { id: string }) => usePendingSend(id),
      { initialProps: { id: 'sess-a' } },
    );
    act(() => {
      result.current.begin('hello');
    });
    rerender({ id: 'sess-b' });
    expect(result.current.pending).toBe(null);
  });
});
