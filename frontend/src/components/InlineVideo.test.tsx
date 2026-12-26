// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import { StrictMode } from 'react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { InlineVideo } from './InlineVideo';

// jsdom has no media playback.
beforeEach(() => {
  vi.spyOn(HTMLMediaElement.prototype, 'pause').mockImplementation(() => {});
  vi.spyOn(HTMLMediaElement.prototype, 'load').mockImplementation(() => {});
});
afterEach(() => vi.restoreAllMocks());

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

it('unloads the video when it leaves the page, so the system cannot resume it', () => {
  const { unmount } = render(<StrictMode><InlineVideo src="/api/file/a" label="Clip" /></StrictMode>);
  const video = screen.getByTestId<HTMLVideoElement>('inline-video');
  expect(video).toHaveAttribute('src', '/api/file/a');
  expect(video.load).not.toHaveBeenCalled();
  unmount();
  expect(video.pause).toHaveBeenCalledOnce();
  expect(video).not.toHaveAttribute('src');
  expect(video.load).toHaveBeenCalledOnce();
});
