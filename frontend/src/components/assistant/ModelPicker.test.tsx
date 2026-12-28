// @vitest-environment jsdom
import { act, createEvent, fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SessionModelEntry } from '../../lib/api';
import { ModelPicker } from './ModelPicker';

describe('ModelPicker effort', () => {
  beforeAll(() => {
    Element.prototype.scrollIntoView = vi.fn();
  });

  const modelEntries: SessionModelEntry[] = [
    { provider: 'a', model: 'plain' },
    { provider: 'a', model: 'think', reasoning: ['low', 'high'] },
    { provider: 'b', model: 'deep', reasoning: ['low', 'max'] },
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
    render(<Picker />);
    return { onModel, onLevel, onClose };
  }

  const level = (name: string) => screen.getByRole('radio', { name });

  it('lets phone users browse, search, and apply an effort while fitting the visible viewport', async () => {
    const user = userEvent.setup();
    const media = Object.assign(new EventTarget(), { matches: true });
    const viewport = Object.assign(new EventTarget(), { scale: 1, height: 720, offsetTop: 0 });
    vi.stubGlobal('matchMedia', () => media);
    vi.stubGlobal('visualViewport', viewport);
    const onModel = vi.fn();
    const onLevel = vi.fn();
    const onClose = vi.fn();
    const { unmount } = render(<ModelPicker open models={[]} currentModel="a/plain"
      modelEntries={[modelEntries[0], { ...modelEntries[2], isFavorite: true }]}
      onSelect={onModel} onClose={onClose} reasoning={{ onSelect: onLevel }} />);
    try {
      const list = screen.getByRole('listbox');
      expect(list).toHaveFocus();
      const source = screen.getByRole('combobox', { name: 'Model platforms' });
      await user.selectOptions(source, 'favorites');
      expect(within(list).getAllByRole('option')).toHaveLength(1);

      const search = screen.getByRole('combobox', { name: /Select a model/ });
      await user.type(search, 'deep');
      expect(search).toHaveFocus();
      const backdrop = screen.getByRole('dialog').parentElement;
      viewport.height = 360;
      viewport.offsetTop = 24;
      viewport.dispatchEvent(new Event('resize'));
      expect(backdrop).toHaveStyle({ height: '360px', top: '24px' });
      viewport.scale = 2;
      viewport.dispatchEvent(new Event('scroll'));
      expect(backdrop?.style.height).toBe('');
      expect(backdrop?.style.top).toBe('');

      await user.click(screen.getByRole('option', { name: /deep/ }));
      expect(list).toHaveFocus();
      await user.click(level('max'));
      await user.click(screen.getByRole('button', { name: 'Use deep' }));
      expect(onModel).toHaveBeenCalledWith('b/deep');
      expect(onLevel).toHaveBeenCalledWith('max');
      expect(onClose).toHaveBeenCalledOnce();
    } finally {
      unmount();
      vi.unstubAllGlobals();
    }
  });

  it('shows the Safari keyboard fallback on Mac', () => {
    const platform = vi.spyOn(window.navigator, 'platform', 'get').mockReturnValue('MacIntel');
    try {
      setup();
      expect(screen.getByText('Safari: Option+Tab if Tab skips controls')).toBeVisible();
    } finally {
      platform.mockRestore();
    }
  });

  it('orders shuffled effort levels lightest first and steps through that same order', async () => {
    const user = userEvent.setup();
    const onLevel = vi.fn();
    render(<ModelPicker open models={[]} currentModel="p/model"
      modelEntries={[{ provider: 'p', model: 'model', reasoning: ['high', 'custom-b', 'ultra', 'low', 'max', 'medium', 'none', 'custom-a', 'minimal', 'xhigh', 'high'] }]}
      onSelect={vi.fn()} onClose={vi.fn()} reasoning={{ onSelect: onLevel }} />);

    expect(screen.getAllByRole('radio').map(radio => radio.textContent)).toEqual([
      'default', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'custom-b', 'custom-a',
    ]);
    expect(level('default')).toBeChecked();
    await user.tab();
    expect(level('default')).toHaveFocus();
    await user.keyboard('{ArrowRight}{ArrowRight}{ArrowRight}');
    expect(level('low')).toBeChecked();
    expect(level('low')).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(onLevel).toHaveBeenCalledWith('low');
  });

  it('opens on the current model and level; clicking the model again applies a changed level', async () => {
    const user = userEvent.setup();
    const { onModel, onLevel, onClose } = setup();
    expect(screen.getByRole('radiogroup', { name: 'Reasoning level' })).toBeInTheDocument();
    expect(level('high')).toBeChecked();
    await user.click(level('default'));
    expect(level('default')).toBeChecked();
    expect(onLevel).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    await user.click(screen.getByRole('option', { name: /think/ }));
    expect(onModel).not.toHaveBeenCalled();
    expect(onLevel).toHaveBeenCalledWith('');
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('confirms the current model and unchanged level without callbacks', async () => {
    const user = userEvent.setup();
    const { onModel, onLevel, onClose } = setup();
    await user.click(screen.getByRole('option', { name: /think/ }));
    expect(onModel).not.toHaveBeenCalled();
    expect(onLevel).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('arms another model on the first click and uses it with the chosen level on the second', async () => {
    const user = userEvent.setup();
    const { onModel, onLevel, onClose } = setup();
    const deep = screen.getByRole('option', { name: /deep/ });
    await user.click(deep);
    expect(onModel).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    expect(deep).toHaveAttribute('data-armed', 'true');
    expect(screen.getAllByRole('radio').map((r) => r.textContent)).toEqual(['default', 'low', 'max']);
    expect(level('default')).toBeChecked(); // "high" is not offered by deep
    expect(screen.getByRole('combobox')).toHaveFocus();
    await user.tab();
    await user.keyboard('{ArrowRight}{ArrowRight}');
    expect(level('max')).toBeChecked();
    await user.click(deep);
    expect(onModel).toHaveBeenCalledWith('b/deep');
    expect(onLevel).toHaveBeenLastCalledWith('max');
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('steps effort with arrow keys, clamps at the ends and confirms with Enter on a level', async () => {
    const user = userEvent.setup();
    const { onModel, onLevel, onClose } = setup();
    await user.tab();
    expect(level('high')).toBeChecked();
    expect(level('high')).toHaveFocus();
    await user.keyboard('{ArrowRight}');
    expect(level('high')).toHaveFocus();
    await user.keyboard('{ArrowLeft}{ArrowLeft}{ArrowLeft}{ArrowLeft}');
    expect(level('default')).toBeChecked();
    expect(level('default')).toHaveFocus();
    await user.keyboard('{ArrowRight}');
    expect(level('low')).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(onModel).not.toHaveBeenCalled();
    expect(onLevel).toHaveBeenCalledWith('low');
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('starts Enter on the current model named in the footer, and the footer follows the keyboard', async () => {
    const user = userEvent.setup();
    const { onModel, onLevel, onClose } = setup();
    expect(screen.getByText('to use think')).toBeInTheDocument();
    await user.keyboard('{Enter}');
    expect(onModel).not.toHaveBeenCalled();
    expect(onLevel).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('moves the footer with arrow keys and uses the highlighted model on Enter', async () => {
    const user = userEvent.setup();
    const { onModel, onLevel } = setup();
    await user.keyboard('{ArrowDown}');
    expect(screen.getByText('to use deep')).toBeInTheDocument();
    await user.keyboard('{ArrowUp}{ArrowUp}');
    expect(screen.queryByRole('radiogroup')).not.toBeInTheDocument(); // plain has no levels
    await user.keyboard('{Enter}');
    expect(onModel).toHaveBeenCalledWith('a/plain');
    expect(onLevel).not.toHaveBeenCalled();
  });

  it('does not carry an effort chosen for one model to another that offers it', async () => {
    const user = userEvent.setup();
    const { onModel, onLevel } = setup();
    await user.click(level('low'));
    await user.click(screen.getByRole('option', { name: /deep/ }));
    expect(level('default')).toBeChecked();
    await user.click(screen.getByRole('option', { name: /deep/ }));
    expect(onModel).toHaveBeenCalledWith('b/deep');
    expect(onLevel).toHaveBeenLastCalledWith('');
  });

  it('selects, not uses, a search result that is only highlighted automatically', async () => {
    const user = userEvent.setup();
    const { onModel, onClose } = setup();
    await user.type(screen.getByRole('combobox'), 'deep');
    const deep = screen.getByRole('option', { name: /deep/ });
    expect(deep).toHaveAttribute('aria-selected', 'true');
    await user.click(deep);
    expect(onModel).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    await user.click(deep);
    expect(onModel).toHaveBeenCalledWith('b/deep');
  });

  it('drops an earlier pick when a search changes the results', async () => {
    const user = userEvent.setup();
    const { onModel, onClose } = setup();
    const search = screen.getByRole('combobox');
    await user.click(screen.getByRole('option', { name: /deep/ })); // armed
    await user.type(search, 'zzz');
    await user.clear(search);
    await user.click(screen.getByRole('option', { name: /deep/ }));
    expect(onModel).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    await user.click(screen.getByRole('option', { name: /deep/ }));
    expect(onModel).toHaveBeenCalledWith('b/deep');
  });

  it('only uses a clicked model when it is the active row', async () => {
    const user = userEvent.setup();
    const { onModel } = setup();
    await user.click(screen.getByRole('option', { name: /deep/ })); // armed and active
    await user.keyboard('{ArrowUp}'); // think is now armed and active
    await user.click(screen.getByRole('option', { name: /deep/ }));
    expect(onModel).not.toHaveBeenCalled();
    expect(screen.getByRole('option', { name: /deep/ })).toHaveAttribute('aria-selected', 'true');
  });

  it('leaves Left/Right to the search field even without a query', async () => {
    const user = userEvent.setup();
    const { onLevel } = setup();
    const search = screen.getByRole('combobox');
    await user.type(search, 'th');
    await user.keyboard('{ArrowLeft}{ArrowLeft}');
    expect((search as HTMLInputElement).selectionStart).toBe(0);
    expect(level('high')).toBeChecked();
    await user.keyboard('{Shift>}{ArrowRight}{/Shift}');
    expect(level('high')).toBeChecked();
    await user.clear(search);
    const emptySearchArrow = createEvent.keyDown(search, { key: 'ArrowLeft' });
    fireEvent(search, emptySearchArrow);
    expect(emptySearchArrow.defaultPrevented).toBe(false);
    expect(level('high')).toBeChecked();
    expect(onLevel).not.toHaveBeenCalled();
  });

  it('uses a model without levels on the first click', async () => {
    const user = userEvent.setup();
    const { onModel, onLevel, onClose } = setup();
    await user.click(screen.getByRole('option', { name: /plain/ }));
    expect(onModel).toHaveBeenCalledWith('a/plain');
    expect(onLevel).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('can search, favorite the highlighted model and confirm its effort using only the keyboard', async () => {
    const user = userEvent.setup();
    const onToggleFavorite = vi.fn();
    const { onModel, onLevel, onClose } = setup('a/think', onToggleFavorite);
    const search = screen.getByRole('combobox');
    expect(search).toHaveFocus();
    await user.keyboard('deep');
    const favorite = screen.getByRole('button', { name: 'Favorite deep' });
    expect(screen.getByRole('listbox')).not.toContainElement(favorite);
    await user.tab();
    expect(favorite).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(onToggleFavorite).toHaveBeenCalledWith('b', 'deep', true, undefined);
    expect(onModel).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    await user.tab();
    expect(level('default')).toHaveFocus();
    await user.keyboard('{ArrowRight}{Enter}');
    expect(onModel).toHaveBeenCalledWith('b/deep');
    expect(onLevel).toHaveBeenCalledWith('low');
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('still lets a pointer star a different row without selecting it or moving focus', async () => {
    const user = userEvent.setup();
    const toggle = vi.fn();
    const { onModel, onClose } = setup('a/think', toggle);
    const row = screen.getByRole('option', { name: /plain/ });
    await user.click(row.querySelector<HTMLElement>('[title="Favorite"]')!);
    expect(toggle).toHaveBeenCalledWith('a', 'plain', true, undefined);
    expect(screen.getByRole('combobox')).toHaveFocus();
    expect(screen.getByRole('option', { name: /think/ })).toHaveAttribute('aria-selected', 'true');
    expect(onModel).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
  });

  it('restores search focus when starring the first model adds tabs', async () => {
    const user = userEvent.setup();
    function Picker() {
      const [starred, setStarred] = useState(false);
      return <ModelPicker open models={[]} modelEntries={[{ provider: 'p', model: 'm', isFavorite: starred }]}
        onSelect={vi.fn()} onClose={vi.fn()} onToggleFavorite={() => setStarred(true)} />;
    }
    render(<Picker />);
    await user.tab();
    expect(screen.getByRole('button', { name: 'Favorite m' })).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(screen.getByRole('tab', { name: 'Favorites' })).toBeVisible();
    expect(screen.getByRole('combobox')).toHaveFocus();
  });

  it('cancels once and returns focus to the opener from a footer action', async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    const onSelect = vi.fn();
    function Picker() {
      const [open, setOpen] = useState(false);
      return <>
        <button onClick={() => setOpen(true)}>Choose model</button>
        {open && <ModelPicker open models={[]} modelEntries={modelEntries} currentModel="a/think"
          onToggleFavorite={vi.fn()} onSelect={onSelect} onClose={() => { onClose(); setOpen(false); }} />}
      </>;
    }
    render(<Picker />);
    const opener = screen.getByRole('button', { name: 'Choose model' });
    await user.tab();
    expect(opener).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(screen.getByRole('option', { name: /think/ })).toHaveAttribute('aria-selected', 'true');
    await user.tab();
    expect(screen.getByRole('button', { name: 'Favorite think' })).toHaveFocus();
    await user.keyboard('{Escape}');
    expect(opener).toHaveFocus();
    expect(onClose).toHaveBeenCalledOnce();
    expect(onSelect).not.toHaveBeenCalled();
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

  it('puts Favorites first and lists only starred models across platforms and providers', async () => {
    const user = userEvent.setup();
    render(<ModelPicker open models={[]} modelEntries={[
      { ...mixed[0], model: 'plain', modelName: 'Plain' },
      { ...mixed[0], modelName: 'Starred Sonnet', isFavorite: true },
      { platform: 'antigravity', platformName: 'Antigravity', provider: 'google', model: 'gemini', modelName: 'Gemini', isFavorite: true },
    ]} onSelect={vi.fn()} onClose={vi.fn()} />);

    const favorites = screen.getByRole('tab', { name: 'Favorites' });
    expect(screen.getAllByRole('tab')[0]).toBe(favorites);
    expect(screen.getAllByRole('option')[0]).toHaveTextContent('Starred Sonnet');
    await user.click(favorites);
    expect(screen.getAllByRole('option')).toHaveLength(2);
    expect(screen.getByRole('option', { name: /Starred Sonnet/ })).toBeVisible();
    expect(screen.getByRole('option', { name: /Gemini.*Antigravity/ })).toBeVisible();
    expect(screen.getByRole('tab', { name: 'Antigravity' }).querySelector('img')).not.toBeNull();
  });

  it('offers Favorites even when all starred models belong to one platform', async () => {
    render(<ModelPicker open models={[]} modelEntries={[{ ...mixed[0], isFavorite: true }]}
      onSelect={vi.fn()} onClose={vi.fn()} />);
    await userEvent.setup().click(screen.getByRole('tab', { name: 'Favorites' }));
    expect(screen.getByRole('option', { name: /Sonnet/ })).toBeVisible();
  });

  it.each([
    ['ArrowDown', ['OpenCode', 'Claude Code', 'All']],
    ['ArrowUp', ['Claude Code', 'OpenCode', 'All']],
  ] as const)('cycles platform tabs with Alt+%s without moving focus or clearing search', async (key, names) => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const onClose = vi.fn();
    render(<ModelPicker open models={[]} modelEntries={mixed} onSelect={onSelect} onClose={onClose} />);
    const input = screen.getByRole('combobox');
    expect(screen.getByText('Switch tabs')).toBeVisible();
    expect(input).toHaveAttribute('aria-keyshortcuts', 'Alt+ArrowUp Alt+ArrowDown');
    await user.click(input);
    await user.type(input, 'Sonnet');
    for (const name of names) {
      await user.keyboard(`{Alt>}{${key}}{/Alt}`);
      expect(screen.getByRole('tab', { name })).toHaveAttribute('aria-selected', 'true');
      expect(input).toHaveFocus();
      expect(input).toHaveValue('Sonnet');
      expect(screen.getAllByRole('option')).toHaveLength(name === 'All' ? 2 : 1);
    }
    expect(onSelect).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    await user.keyboard('{Alt>}{ArrowUp}{/Alt}{Enter}');
    expect(onSelect).toHaveBeenCalledWith('claudecode:anthropic/sonnet');
  });

  it('keeps Left/Right and Shift selection for the search text when tabs are shown', async () => {
    const user = userEvent.setup();
    render(<ModelPicker open models={[]} modelEntries={mixed} onSelect={vi.fn()} onClose={vi.fn()} />);
    const input = screen.getByRole('combobox') as HTMLInputElement;
    await user.type(input, 'Son');
    await user.keyboard('{ArrowLeft}');
    expect(input.selectionStart).toBe(2);
    // jsdom does not extend selections itself; the picker must leave the key alone.
    for (const init of [{ key: 'ArrowLeft', shiftKey: true }, { key: 'ArrowRight', shiftKey: true }, { key: 'ArrowDown', shiftKey: true }, { key: 'ArrowRight' }]) {
      const event = createEvent.keyDown(input, init);
      fireEvent(input, event);
      expect(event.defaultPrevented).toBe(false);
    }
    expect(screen.getByRole('tab', { name: 'All' })).toHaveAttribute('aria-selected', 'true');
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
