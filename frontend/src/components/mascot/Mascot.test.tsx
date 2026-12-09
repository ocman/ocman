// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { Mascot } from './Mascot';

afterEach(() => vi.restoreAllMocks());

it('renders an accessible mascot that follows the emotion prop', () => {
  const { rerender, container } = render(<Mascot emotion="happy" size={64} />);
  const img = screen.getByRole('img', { name: 'ocman mascot, happy' });
  expect(img).toHaveStyle({ width: '64px', height: '64px' });
  expect(container.querySelectorAll('svg')).toHaveLength(1);
  expect(container.querySelector('svg')).toHaveAttribute('aria-hidden', 'true');

  rerender(<Mascot emotion="sad" size={64} label="Build failed" />);
  expect(screen.getByRole('img', { name: 'Build failed' })).toHaveAttribute('data-emotion', 'sad');
  expect(container.querySelectorAll('svg')).toHaveLength(1);
});

it('can be decorative', () => {
  const { container } = render(<Mascot label="" />);
  expect(screen.queryByRole('img')).toBeNull();
  expect(container.querySelector('.oc-mascot')).toHaveAttribute('aria-hidden', 'true');
  expect(container.querySelector('.oc-mascot')).toHaveAttribute('data-emotion', 'logo');
});

it('animates on frames and stops when unmounted', () => {
  const frames: FrameRequestCallback[] = [];
  let ids = 0;
  vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => { frames.push(cb); return ++ids; });
  const cancel = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {});
  const { container, unmount } = render(<Mascot emotion="love" />);
  frames.shift()?.(performance.now() + 500);
  expect(frames).toHaveLength(1);
  unmount();
  expect(cancel).toHaveBeenCalledWith(2);
  expect(container.querySelector('svg')).toBeNull();
});

it('stops requesting frames once a reduced-motion mascot settles', () => {
  vi.stubGlobal('matchMedia', (q: string) => ({ matches: q.includes('reduce'), media: q, addEventListener() {}, removeEventListener() {} }));
  const frames: FrameRequestCallback[] = [];
  vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => { frames.push(cb); return frames.length; });
  const { rerender } = render(<Mascot emotion="happy" />);
  frames.shift()?.(performance.now());
  expect(frames).toHaveLength(0);

  rerender(<Mascot emotion="sad" />);
  expect(frames).toHaveLength(1);
  frames.shift()?.(performance.now() + 100);
  expect(frames).toHaveLength(1);
  frames.shift()?.(performance.now() + 2000);
  expect(frames).toHaveLength(0);
  vi.unstubAllGlobals();
});

it('does not count time spent at rest towards the next change', () => {
  vi.stubGlobal('matchMedia', (q: string) => ({ matches: q.includes('reduce'), media: q, addEventListener() {}, removeEventListener() {} }));
  const frames: FrameRequestCallback[] = [];
  vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => { frames.push(cb); return frames.length; });
  const base = 1000;
  const now = vi.spyOn(performance, 'now').mockReturnValue(base);
  const { rerender } = render(<Mascot emotion="happy" />);
  frames.shift()?.(base);
  expect(frames).toHaveLength(0);

  now.mockReturnValue(base + 5000); // five seconds at rest
  rerender(<Mascot emotion="sad" />);
  frames.shift()?.(base + 5016);
  expect(frames, 'the change is still running after its first frame').toHaveLength(1);
  vi.unstubAllGlobals();
});
