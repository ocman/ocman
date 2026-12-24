// @vitest-environment jsdom

import { renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Session } from '../../lib/api';
import { useShortcutRegistry } from '../../lib/shortcutRegistry';
import { useSessionShortcuts } from './useSessionShortcuts';

afterEach(() => useShortcutRegistry.setState({ shortcuts: new Map() }));

describe('useSessionShortcuts', () => {
  it('allows creating a conversation before a native session or runtime exists', () => {
    const create = vi.fn();
    renderHook(() => useSessionShortcuts({
      session: null, jumpToSession: vi.fn(),
      handleVSCodeShortcut: vi.fn(), handleNewSession: create, handleNewChildSession: vi.fn(),
      openMessageJumpPicker: vi.fn(), openModelPicker: vi.fn(),
    }));
    const shortcut = useShortcutRegistry.getState().shortcuts.get('session.new-session');
    expect(shortcut?.enabled?.()).not.toBe(false);
    shortcut?.handler(new KeyboardEvent('keydown'));
    expect(create).toHaveBeenCalledOnce();
  });
  it('registers Alt+M to open the composer model picker directly', () => {
    const openModelPicker = vi.fn();
    renderHook(() => useSessionShortcuts({
      session: null,
      jumpToSession: vi.fn(),
      handleVSCodeShortcut: vi.fn(),
      handleNewSession: vi.fn(),
      handleNewChildSession: vi.fn(),
      openMessageJumpPicker: vi.fn(),
      openModelPicker,
    }));

    useShortcutRegistry.getState().shortcuts.get('session.change-model')?.handler(new KeyboardEvent('keydown'));
    expect(openModelPicker).toHaveBeenCalledOnce();
  });

  it('creates a child only from an existing session', () => {
    const create = vi.fn();
    const options = { session: null, jumpToSession: vi.fn(), handleVSCodeShortcut: vi.fn(), handleNewSession: vi.fn(),
      handleNewChildSession: create, openMessageJumpPicker: vi.fn(), openModelPicker: vi.fn() };
    const { rerender } = renderHook((session: Session | null) => useSessionShortcuts({ ...options, session }), { initialProps: null as Session | null });
    const shortcut = () => useShortcutRegistry.getState().shortcuts.get('session.new-child-session');
    expect(shortcut()?.enabled?.()).toBe(false);
    rerender({ id: 's1' } as Session);
    expect(shortcut()?.enabled?.()).toBe(true);
    shortcut()?.handler(new KeyboardEvent('keydown'));
    expect(create).toHaveBeenCalledOnce();
  });
});
