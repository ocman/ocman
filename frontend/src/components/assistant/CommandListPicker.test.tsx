// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeAll, describe, expect, it, vi } from 'vitest';
import { CommandListPicker } from './CommandListPicker';

interface Entry { value: string; label: string }

const entries: Entry[] = [
  { value: 'a', label: 'alpha' },
  { value: 'b', label: 'beta' },
  { value: 'c', label: 'gamma' },
  { value: 'd', label: 'banana-frontend' },
];

describe('CommandListPicker', () => {
  beforeAll(() => {
    Element.prototype.scrollIntoView = vi.fn();
  });

  function renderPicker(overrides: Partial<React.ComponentProps<typeof CommandListPicker<Entry>>> = {}) {
    const onSelect = vi.fn();
    const onClose = vi.fn();
    render(
      <CommandListPicker<Entry>
        open
        entries={entries}
        fuseKeys={['label']}
        renderRow={(e) => <span>{e.label}</span>}
        placeholder={(n) => `Pick (${n})`}
        emptyMessage="Nothing"
        isCurrent={(e) => e.value === 'b'}
        onSelect={onSelect}
        onClose={onClose}
        {...overrides}
      />,
    );
    return { onSelect, onClose };
  }

  describe('searchable (default)', () => {
    it('only steps back on unmodified Backspace in an empty search', async () => {
      const onBack = vi.fn();
      const user = userEvent.setup();
      renderPicker({ onBack });
      await user.keyboard('{Alt>}{Backspace}{/Alt}{Control>}{Backspace}{/Control}{Meta>}{Backspace}{/Meta}{Shift>}{Backspace}{/Shift}');
      expect(onBack).not.toHaveBeenCalled();
      await user.keyboard('a{Backspace}');
      expect(onBack).not.toHaveBeenCalled();
      await user.keyboard('{Backspace}');
      expect(onBack).toHaveBeenCalledOnce();
    });

    it('keeps Shift+Enter as a way to accept the highlighted result', async () => {
      const { onSelect, onClose } = renderPicker();
      await userEvent.setup().keyboard('{Shift>}{Enter}{/Shift}');
      expect(onSelect).toHaveBeenCalledWith('a');
      expect(onClose).toHaveBeenCalledOnce();
    });

    it('ranks by match quality, with pinned entries above every other match', async () => {
      const user = userEvent.setup();
      const ranked: Entry[] = [
        { value: 'x', label: 'my-sonnet-fav' },
        { value: 'y', label: 'old-sonnet' },
        { value: 'z', label: 'sonnet' },
      ];
      const { unmount } = render(
        <CommandListPicker<Entry>
          open entries={ranked} fuseKeys={['label']} renderRow={(e) => <span>{e.label}</span>}
          placeholder={() => 'Pick'} emptyMessage="Nothing" isCurrent={() => false}
          onSelect={vi.fn()} onClose={vi.fn()}
        />,
      );
      await user.type(screen.getByRole('combobox'), 'sonnet');
      // exact first, then word-start substrings (earlier position wins)
      expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual(['sonnet', 'my-sonnet-fav', 'old-sonnet']);
      unmount();

      render(
        <CommandListPicker<Entry>
          open entries={ranked} fuseKeys={['label']} renderRow={(e) => <span>{e.label}</span>}
          placeholder={() => 'Pick'} emptyMessage="Nothing" isCurrent={() => false}
          pinned={(e) => e.value === 'x'} onSelect={vi.fn()} onClose={vi.fn()}
        />,
      );
      await user.type(screen.getByRole('combobox'), 'sonnet');
      expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual(['my-sonnet-fav', 'sonnet', 'old-sonnet']);
    });

  });

  describe('searchable={false}', () => {
    it('renders a title instead of an input and starts on the current row', async () => {
      const user = userEvent.setup();
      const { onSelect } = renderPicker({ searchable: false, dialogClassName: 'x-narrow' });

      expect(screen.queryByRole('combobox')).not.toBeInTheDocument();
      expect(screen.getByText('Pick (4)')).toBeInTheDocument();
      expect(screen.getByRole('dialog')).toHaveClass('x-narrow');
      expect(screen.getByRole('option', { name: 'beta' })).toHaveAttribute('aria-selected', 'true');

      await user.keyboard('{ArrowUp}{ArrowUp}{ArrowDown}');
      expect(screen.getByRole('option', { name: 'beta' })).toHaveAttribute('aria-selected', 'true');

      await user.keyboard('{Enter}');
      expect(onSelect).toHaveBeenCalledWith('b');
    });

  });
});
