// @vitest-environment jsdom

import { fireEvent, render, screen } from '@testing-library/react';
import { beforeAll, describe, expect, it, vi } from 'vitest';
import { MovePicker } from './MovePicker';

beforeAll(() => {
  Element.prototype.scrollIntoView = vi.fn();
});

describe('MovePicker', () => {

  it('selects a known directory or opens the custom path dialog', () => {
    const onSelect = vi.fn();
    const onCustom = vi.fn();
    render(
      <MovePicker
        open
        currentDirectory="/current"
        directories={['/other']}
        onSelect={onSelect}
        onCustom={onCustom}
        onClose={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByText('/other'));
    expect(onSelect).toHaveBeenCalledWith('/other');

    fireEvent.click(screen.getByText('/current'));
    expect(onSelect).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByText('Choose another directory...'));
    expect(onCustom).toHaveBeenCalledTimes(1);
  });
});

