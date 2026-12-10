// @vitest-environment jsdom
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { StlViewer } from './StlViewer';
import { MAX_STL_BYTES } from './limits';

const scene = vi.hoisted(() => ({ reset: vi.fn(), dispose: vi.fn() }));
const worker = vi.hoisted(() => ({
  receive: undefined as ((event: { data: { positions: Float32Array } }) => void) | undefined,
  post: vi.fn(), terminate: vi.fn(), mount: vi.fn(),
}));
vi.mock('./stlScene', () => ({ mountStlScene: () => { worker.mount(); return scene; } }));
vi.mock('./stl.worker?worker', () => ({
  default: class {
    onmessage?: (event: { data: { positions: Float32Array } }) => void;
    postMessage() { worker.receive = this.onmessage; worker.post(); }
    terminate() { worker.terminate(); }
  },
}));

afterEach(() => { vi.unstubAllGlobals(); vi.clearAllMocks(); vi.useRealTimers(); worker.receive = undefined; });

const completeParse = () => worker.receive?.({ data: { positions: new Float32Array(9) } });

it('loads the owner file, then lets the user reset and close the view', async () => {
  const fetchFile = vi.fn().mockResolvedValue(new Response(new Uint8Array(100)));
  vi.stubGlobal('fetch', fetchFile);
  const path = '/api/remote-resources/owner/api/artifacts/a/files/0';
  const { unmount } = render(<StlViewer url={path} name="Part.STL" />);
  expect(screen.getByRole('status')).toHaveTextContent('Loading STL');
  await waitFor(() => expect(worker.post).toHaveBeenCalledOnce());
  act(completeParse);
  fireEvent.click(await screen.findByRole('button', { name: 'Reset view' }));
  expect(scene.reset).toHaveBeenCalledOnce();
  expect(fetchFile.mock.calls[0][0].pathname).toBe(path);
  unmount();
  expect(scene.dispose).toHaveBeenCalledOnce();
});

it('terminates an active parser on close and discards a late result', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(new Uint8Array(100))));
  const { unmount } = render(<StlViewer url="/api/artifacts/a/files/0" name="Part.STL" />);
  await waitFor(() => expect(worker.post).toHaveBeenCalledOnce());
  unmount();
  expect(worker.terminate).toHaveBeenCalledOnce();
  act(completeParse);
  expect(worker.mount).not.toHaveBeenCalled();
});

it('terminates an active parser on timeout and keeps the error when a late result arrives', async () => {
  vi.useFakeTimers();
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(new Uint8Array(100))));
  render(<StlViewer url="/api/artifacts/a/files/0" name="Part.STL" />);
  await vi.waitFor(() => expect(worker.post).toHaveBeenCalledOnce());
  act(() => vi.advanceTimersByTime(20_000));
  expect(worker.terminate).toHaveBeenCalledOnce();
  act(completeParse);
  expect(screen.getByRole('alert')).toHaveTextContent('STL preview timed out');
  expect(worker.mount).not.toHaveBeenCalled();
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
