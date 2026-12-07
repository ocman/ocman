// @vitest-environment jsdom
import { act, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SessionModelEntry } from '../../lib/api';
import { ModelPicker } from './ModelPicker';

describe('ModelPicker reasoning sidebar', () => {
  const modelEntries: SessionModelEntry[] = [
    { provider: 'a', model: 'plain' },
    { provider: 'a', model: 'think', reasoning: ['low', 'high'] },
    { provider: 'b', model: 'deep', reasoning: ['max'] },
  ];

  function setup(initialModel = 'a/think', onToggleFavorite?: () => void) {
    const onModel = vi.fn();
    const onLevel = vi.fn();
    const onClose = vi.fn();
    function Picker() {
      const [model, setModel] = useState(initialModel);
      const [level, setLevel] = useState('high');
      return <ModelPicker open models={[]} modelEntries={modelEntries} currentModel={model}
        onSelect={(value) => { onModel(value); setModel(value); setLevel(''); }} onClose={onClose} onToggleFavorite={onToggleFavorite}
        reasoning={{ current: level, onSelect: (value) => { onLevel(value); setLevel(value); } }} />;
    }
    Element.prototype.scrollIntoView = vi.fn();
    render(<Picker />);
    return { onModel, onLevel, onClose };
  }

  it('marks the current level and clears the override with Default without reselecting the model', async () => {
    const user = userEvent.setup();
    const { onModel, onLevel, onClose } = setup();
    expect(screen.getByRole('button', { name: 'high', pressed: true })).toBeInTheDocument();
    await user.click(screen.getByRole('option', { name: /think/ }));
    expect(onModel).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Default' }));
    expect(onLevel).toHaveBeenCalledWith('');
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('wraps backward from the active level and returns to search without applying a change', async () => {
    const user = userEvent.setup();
    const { onLevel, onClose } = setup();
    const search = screen.getByRole('combobox');
    expect(search).toHaveFocus();
    await user.tab({ shift: true });
    expect(screen.getByRole('button', { name: 'low' })).toHaveFocus();
    await user.tab({ shift: true });
    expect(screen.getByRole('button', { name: 'Default' })).toHaveFocus();
    await user.tab({ shift: true });
    expect(screen.getByRole('button', { name: 'high', pressed: true })).toHaveFocus();
    await user.keyboard('{ArrowLeft}');
    expect(search).toHaveFocus();
    expect(onLevel).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
  });

  it('can reach every favorite by tabbing past the reasoning levels', async () => {
    const user = userEvent.setup();
    const onToggleFavorite = vi.fn();
    const { onLevel, onModel, onClose } = setup('a/think', onToggleFavorite);
    const favorites = screen.getAllByRole('button', { name: 'Add to favorites' });
    await user.tab();
    expect(screen.getByRole('button', { name: 'Default' })).toHaveFocus();
    await user.tab({ shift: true });
    expect(favorites.at(-1)).toHaveFocus();
    await user.tab();
    await user.tab();
    await user.tab();
    expect(screen.getByRole('button', { name: 'high' })).toHaveFocus();
    for (const favorite of favorites) {
      await user.tab();
      expect(favorite).toHaveFocus();
      await user.keyboard('{Enter}');
    }
    expect(onToggleFavorite.mock.calls.map(([, model]) => model)).toEqual(['plain', 'think', 'deep']);
    expect(onLevel).not.toHaveBeenCalled();
    expect(onModel).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    await user.tab();
    expect(screen.getByRole('button', { name: 'Default' })).toHaveFocus();
  });
});

describe('ModelPicker cooldown', () => {
  beforeAll(() => {
    Element.prototype.scrollIntoView = vi.fn();
  });
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-01-01T00:00:00Z'));
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  const entries: SessionModelEntry[] = [
    { provider: 'a', model: 'x', isAvailable: true, cooldownUntil: '2026-01-01T00:01:30Z' },
    { provider: 'b', model: 'y', isAvailable: true },
  ];

  function renderPicker() {
    const onSelect = vi.fn();
    render(<ModelPicker open models={[]} modelEntries={entries} onSelect={onSelect} onClose={vi.fn()} />);
    return { onSelect };
  }

  const row = (name: string) => screen.getAllByRole('option').find((o) => o.textContent?.includes(name))!;

  it('counts down and clears the mark once the cooldown expires', () => {
    renderPicker();
    act(() => { vi.advanceTimersByTime(30_000); });
    expect(row('x').textContent).toContain('unavailable · 1m 0s');
    act(() => { vi.advanceTimersByTime(61_000); });
    expect(row('x').textContent).not.toContain('unavailable');
  });

  it('lists a hidden lookup alias once and shows usage hints', () => {
    render(<ModelPicker open models={[]} modelEntries={[
      { provider: 'anthropic', model: 'opus', modelName: 'Opus', description: 'Most capable', isAvailable: true },
      { provider: 'anthropic', model: 'claude-opus-4-7', modelName: 'Opus', description: 'Most capable', isAvailable: true, hidden: true },
    ]} onSelect={vi.fn()} onClose={vi.fn()} />);
    expect(screen.getAllByRole('option')).toHaveLength(1);
    expect(row('Opus').textContent).toContain('Most capable');
  });
});

describe('ModelPicker platforms', () => {
  beforeAll(() => {
    Element.prototype.scrollIntoView = vi.fn();
  });

  const mixed: SessionModelEntry[] = [
    { platform: 'opencode', platformName: 'OpenCode', provider: 'anthropic', model: 'sonnet', modelName: 'Sonnet' },
    { platform: 'claudecode', platformName: 'Claude Code', provider: 'anthropic', model: 'sonnet', modelName: 'Sonnet' },
  ];

  it.each([
    ['ArrowRight', ['OpenCode', 'Claude Code', 'All']],
    ['ArrowLeft', ['Claude Code', 'OpenCode', 'All']],
  ] as const)('cycles platform tabs with %s without moving focus or clearing search', async (key, names) => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const onClose = vi.fn();
    render(<ModelPicker open models={[]} modelEntries={mixed} onSelect={onSelect} onClose={onClose} />);
    const input = screen.getByRole('combobox');
    await user.click(input);
    await user.type(input, 'Sonnet');
    for (const name of names) {
      await user.keyboard(`{${key}}`);
      expect(screen.getByRole('tab', { name })).toHaveAttribute('aria-selected', 'true');
      expect(input).toHaveFocus();
      expect(input).toHaveValue('Sonnet');
      expect(screen.getAllByRole('option')).toHaveLength(name === 'All' ? 2 : 1);
    }
    expect(onSelect).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    await user.keyboard('{ArrowLeft}{Enter}');
    expect(onSelect).toHaveBeenCalledWith('claudecode:anthropic/sonnet');
  });

  it.each([
    { models: ['anthropic/sonnet'] },
    { models: [], modelEntries: [mixed[0]] },
    { models: [], modelEntries: [mixed[1]] },
    { models: [], modelEntries: [mixed[0], { ...mixed[1], hidden: true }] },
  ])('hides tabs without multiple visible platforms: %j', (props) => {
    render(<ModelPicker open {...props} onSelect={vi.fn()} onClose={vi.fn()} />);
    expect(screen.queryByRole('tablist')).not.toBeInTheDocument();
  });

});
