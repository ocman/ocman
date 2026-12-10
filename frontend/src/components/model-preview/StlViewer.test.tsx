// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { StlViewer } from './StlViewer';
import { MAX_STL_BYTES } from './limits';

const scene = vi.hoisted(() => ({ reset: vi.fn(), dispose: vi.fn() }));
vi.mock('./stlScene', () => ({ mountStlScene: () => scene }));
vi.mock('./stl.worker?worker', () => ({
  default: class {
    onmessage?: (event: { data: { positions: Float32Array } }) => void;
    postMessage() { this.onmessage?.({ data: { positions: new Float32Array(9) } }); }
    terminate() {}
  },
}));

afterEach(() => { vi.unstubAllGlobals(); vi.clearAllMocks(); });

it('loads the owner file, then lets the user reset and close the view', async () => {
  const fetchFile = vi.fn().mockResolvedValue(new Response(new Uint8Array(100)));
  vi.stubGlobal('fetch', fetchFile);
  const path = '/api/remote-resources/owner/api/artifacts/a/files/0';
  const { unmount } = render(<StlViewer url={path} name="Part.STL" />);
  expect(screen.getByRole('status')).toHaveTextContent('Loading STL');
  fireEvent.click(await screen.findByRole('button', { name: 'Reset view' }));
  expect(scene.reset).toHaveBeenCalledOnce();
  expect(fetchFile.mock.calls[0][0].pathname).toBe(path);
  unmount();
  expect(scene.dispose).toHaveBeenCalledOnce();
});

it('reports an unavailable owner without providing a broken canvas', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('Offline', { status: 503 })));
  render(<StlViewer url="/api/artifacts/a/files/0" name="Part.STL" />);
  expect(await screen.findByRole('alert')).toHaveTextContent('Could not load STL (HTTP 503). Download the file');
  expect(screen.queryByRole('button', { name: 'Reset view' })).not.toBeInTheDocument();
});

it('cancels the request when the preview closes before its bytes arrive', () => {
  const fetchFile = vi.fn(() => new Promise(() => {}));
  vi.stubGlobal('fetch', fetchFile);
  const { unmount } = render(<StlViewer url="/api/artifacts/a/files/0" name="Part.STL" />);
  const { signal } = vi.mocked(fetch).mock.calls[0][1] as RequestInit;
  expect(signal?.aborted).toBe(false);
  unmount();
  expect(signal?.aborted).toBe(true);
  expect(scene.dispose).not.toHaveBeenCalled();
});

it.each([true, false])('refuses oversized STL bytes with Content-Length present: %s', async (hasLength) => {
  const cancel = vi.fn();
  const body = new ReadableStream({
    start(controller) { controller.enqueue(new Uint8Array(hasLength ? 1 : MAX_STL_BYTES + 1)); },
    cancel,
  });
  const headers = hasLength ? { 'Content-Length': String(MAX_STL_BYTES + 1) } : undefined;
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(body, { headers })));
  render(<StlViewer url="/api/artifacts/a/files/0" name="Part.STL" />);
  expect(await screen.findByRole('alert')).toHaveTextContent('STL exceeds the 16 MiB preview limit');
  expect(cancel).toHaveBeenCalledOnce();
});
