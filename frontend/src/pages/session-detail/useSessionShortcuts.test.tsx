// @vitest-environment jsdom

import { renderHook } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useShortcutRegistry } from '../../lib/shortcutRegistry';
import { useSessionShortcuts } from './useSessionShortcuts';

afterEach(() => useShortcutRegistry.setState({ shortcuts: new Map() }));

describe('useSessionShortcuts', () => {
  it('allows creating a conversation before a native session or runtime exists', () => {
    const create = vi.fn();
    renderHook(() => useSessionShortcuts({
      session: null, jumpToSession: vi.fn(),
      handleVSCodeShortcut: vi.fn(), handleNewSession: create,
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
      openMessageJumpPicker: vi.fn(),
      openModelPicker,
    }));

    useShortcutRegistry.getState().shortcuts.get('session.change-model')?.handler(new KeyboardEvent('keydown'));
    expect(openModelPicker).toHaveBeenCalledOnce();
  });

});
