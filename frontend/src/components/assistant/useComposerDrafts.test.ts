// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, renderHook } from '@testing-library/react';
import { useRef } from 'react';
import { useComposerDrafts } from './useComposerDrafts';
import { getDraft, resetDraftTextsForTests, saveDraft } from '../../lib/composerDraft';

function setup(sessionId: string | undefined, el: HTMLTextAreaElement) {
  return renderHook(
    ({ sid }: { sid: string | undefined }) => {
      const inputRef = useRef<HTMLTextAreaElement | null>(el);
      const inFlightRef = useRef<string | null>(null);
      return useComposerDrafts(inputRef, sid, inFlightRef);
    },
    { initialProps: { sid: sessionId } },
  );
}

describe('useComposerDrafts', () => {
  let el: HTMLTextAreaElement;

  beforeEach(() => {
    vi.useFakeTimers();
    resetDraftTextsForTests();
    // jsdom's localStorage is only partially implemented in this setup;
    // plant a full in-memory stub so getDraft/saveDraft work.
    const data = new Map<string, string>();
    Object.defineProperty(window, 'localStorage', {
      configurable: true,
      value: {
        getItem: (k: string) => (data.has(k) ? data.get(k)! : null),
        setItem: (k: string, v: string) => { data.set(k, String(v)); },
        removeItem: (k: string) => { data.delete(k); },
        clear: () => { data.clear(); },
      },
    });
    el = document.createElement('textarea');
    document.body.appendChild(el);
  });

  afterEach(() => {
    vi.runOnlyPendingTimers();
    vi.useRealTimers();
    el.remove();
  });

  it('reloads the draft when the session changes', () => {
    saveDraft('s1', 'draft one');
    saveDraft('s2', 'draft two');
    const { rerender } = setup('s1', el);
    expect(el.value).toBe('draft one');
    act(() => rerender({ sid: 's2' }));
    expect(el.value).toBe('draft two');
  });

  it('does not let a delayed empty autosave drop a newer edit from another composer', () => {
    saveDraft('shared', 'original');
    const peerEl = document.createElement('textarea');
    const clearer = setup('shared', el);
    const peer = setup('shared', peerEl);
    act(() => clearer.result.current.scheduleDraftSave('shared', () => ''));
    act(() => vi.advanceTimersByTime(100));
    peerEl.value = 'newer peer edit';
    act(() => peer.result.current.scheduleDraftSave('shared', () => peerEl.value));
    act(() => vi.advanceTimersByTime(300));
    expect(getDraft('shared')).toBe('newer peer edit');
    act(() => peer.unmount());
    expect(getDraft('shared')).toBe('newer peer edit');
  });

  it('shows text restored after mount in an untouched composer, but never over a user edit', () => {
    setup('recovered', el);
    // Another tab's failed start restores the prompt after this composer mounted.
    act(() => saveDraft('recovered', 'restored prompt'));
    expect(el.value).toBe('restored prompt');
    const editedEl = document.createElement('textarea');
    const edited = setup('edited', editedEl);
    editedEl.value = 'typing';
    act(() => edited.result.current.scheduleDraftSave('edited', () => editedEl.value));
    act(() => saveDraft('edited', 'restored elsewhere'));
    expect(editedEl.value).toBe('typing');
  });

  it('clears the stored draft on unmount when the textarea is empty', () => {
    saveDraft('s1', 'stale');
    const { unmount } = setup('s1', el);
    el.value = '';
    act(() => unmount());
    expect(getDraft('s1')).toBe('');
  });
});
