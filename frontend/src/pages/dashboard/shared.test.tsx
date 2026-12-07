// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { MetricsPagination } from './shared';

describe('MetricsPagination', () => {

  it.each([
    { page: 0, total: 21, text: 'Page 1 / 3', previousDisabled: true, nextDisabled: false, calls: [1] },
    { page: 1, total: 21, text: 'Page 2 / 3', previousDisabled: false, nextDisabled: false, calls: [0, 2] },
    { page: 2, total: 21, text: 'Page 3 / 3', previousDisabled: false, nextDisabled: true, calls: [1] },
    { page: 1, total: 20, text: 'Page 2 / 2', previousDisabled: false, nextDisabled: true, calls: [0] },
  ])('keeps zero-based callbacks and boundaries for $text with $total items', ({ page, total, text, previousDisabled, nextDisabled, calls }) => {
    const onChange = vi.fn();
    render(<MetricsPagination page={page} pageSize={10} total={total} onChange={onChange} />);
    expect(screen.getByRole('group', { name: 'Pagination' })).toHaveTextContent(text);
    const previous = screen.getByRole('button', { name: 'Prev' });
    const next = screen.getByRole('button', { name: 'Next' });
    expect(previous).toHaveProperty('disabled', previousDisabled);
    expect(next).toHaveProperty('disabled', nextDisabled);
    fireEvent.click(previous);
    fireEvent.click(next);
    expect(onChange.mock.calls).toEqual(calls.map((value) => [value]));
    expect(screen.getByText(text)).toBeInTheDocument();
  });
});
