// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import { beforeAll, describe, expect, it, vi } from 'vitest';
import { ReasoningPicker } from './ReasoningPicker';

describe('ReasoningPicker', () => {
  // jsdom lacks scrollIntoView, which the picker calls when the
  // selection moves.
  beforeAll(() => {
    Element.prototype.scrollIntoView = vi.fn();
  });

  function renderPicker(overrides: Partial<React.ComponentProps<typeof ReasoningPicker>> = {}) {
    const onSelect = vi.fn();
    const onClose = vi.fn();
    render(
      <ReasoningPicker
        open
        options={['low', 'high']}
        current="low"
        onSelect={onSelect}
        onClose={onClose}
        {...overrides}
      />,
    );
    return { onSelect, onClose };
  }

  it('renders nothing without options', () => {
    renderPicker({ options: [] });
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

});
