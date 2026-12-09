// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { InlineVideo } from './InlineVideo';

it('falls back to a link when the browser cannot play the file', () => {
  const { rerender } = render(<InlineVideo src="/api/file/a" label="" />);
  const video = screen.getByTestId('inline-video');
  expect(video).toHaveAccessibleName('Video');
  expect(video).toHaveAttribute('playsinline');
  fireEvent.error(video);
  const link = screen.getByTestId('inline-video-fallback');
  expect(link).toHaveAttribute('href', '/api/file/a');
  expect(link).toHaveTextContent('Video');
  rerender(<InlineVideo src="/api/file/b" label="Next" />);
  expect(screen.getByTestId('inline-video')).toHaveAttribute('src', '/api/file/b');
});
