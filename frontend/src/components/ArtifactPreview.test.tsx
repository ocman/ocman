// @vitest-environment jsdom
import { act, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { ArtifactPreview } from './ArtifactPreview';

afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks(); });

it('announces loading and errors, then clears the error for a different preview', async () => {
  let finish!: (response: Response) => void;
  const fetchPreview = vi.fn(() => new Promise<Response>(resolve => { finish = resolve; }));
  vi.stubGlobal('fetch', fetchPreview);
  vi.spyOn(console, 'warn').mockImplementation(() => {});
  const { rerender } = render(<ArtifactPreview item={{ kind: 'file', name: 'report.txt', mime: 'text/plain', url: '/report.txt' }} />);
  expect(screen.getByRole('status')).toHaveTextContent('Loading preview');
  await act(async () => finish(new Response('Unavailable', { status: 503 })));
  expect(await screen.findByRole('alert')).toHaveTextContent('Preview unavailable');
  expect(screen.queryByRole('status')).not.toBeInTheDocument();
  rerender(<ArtifactPreview item={{ kind: 'file', name: 'next.txt', mime: 'text/plain', url: '/next.txt' }} />);
  expect(screen.getByRole('status')).toHaveTextContent('Loading preview');
  expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  await act(async () => finish(new Response('Next preview loaded')));
  expect(await screen.findByTestId('artifact-preview-text')).toHaveTextContent('Next preview loaded');
});

it('plays video artifacts inline', () => {
  render(<ArtifactPreview item={{ kind: 'file', name: 'demo.webm', mime: 'video/webm', url: '/api/artifacts/a1/files/2' }} />);
  const video = screen.getByTestId('inline-video');
  expect(video).toHaveAccessibleName('demo.webm');
  expect(video).toHaveAttribute('src', '/api/artifacts/a1/files/2');
  expect(video).toHaveAttribute('controls');
});

it('offers STL preview only in opted-in artifact views and does not fetch before a click', () => {
  const fetchPreview = vi.fn();
  vi.stubGlobal('fetch', fetchPreview);
  const item = { kind: 'file' as const, name: 'Bracket.STL', mime: 'application/octet-stream', url: '/api/artifacts/a1/files/3' };
  const { rerender } = render(<ArtifactPreview item={item} />);
  expect(screen.queryByRole('button', { name: 'Preview 3D' })).not.toBeInTheDocument();
  rerender(<ArtifactPreview item={item} allow3D />);
  expect(screen.getByRole('button', { name: 'Preview 3D' })).toBeVisible();
  expect(fetchPreview).not.toHaveBeenCalled();
});
