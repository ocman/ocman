// @vitest-environment jsdom
import { renderHook } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import type { SlashCommand } from '../../lib/api';

const commands = vi.fn<(sid: string, signal?: AbortSignal, platform?: string) => Promise<SlashCommand[]>>();
vi.mock('../../lib/api', () => ({ api: { commands: (sid: string, signal?: AbortSignal, platform?: string) => commands(sid, signal, platform) } }));

import { useSlashMenu } from './useSlashMenu';

const vis = { hasModels: true, hasAgents: true, activeAgent: 'build', hasVariants: false };

describe('useSlashMenu', () => {
  it('lists /undo, /redo and /restart-opencode only where the platform supports them', () => {
    commands.mockResolvedValue([]);
    const names = (v: typeof vis & { revert?: boolean; runtimeRestart?: boolean }) =>
      renderHook(() => useSlashMenu(undefined, v, [])).result.current.filtered.map((c) => c.name);
    expect(names(vis)).not.toEqual(expect.arrayContaining(['undo']));
    expect(names(vis)).not.toContain('redo');
    expect(names(vis)).not.toContain('restart-opencode');
    expect(names({ ...vis, revert: true, runtimeRestart: true })).toEqual(expect.arrayContaining(['undo', 'redo', 'restart-opencode']));
  });

});

