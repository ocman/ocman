// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { droppedImageSource, readDroppedImage } from './composerImageDrop';

afterEach(() => vi.useRealTimers());

it('recognizes direct image URLs without treating other links or relative paths as images', () => {
  const image = 'https://example.test/shot.PNG?download=1';
  const source = (uri: string, html = '') => droppedImageSource({
    getData: (type: string) => type === 'text/html' ? html : uri,
  } as DataTransfer);
  expect(source(`# Comment\r\n${image}`, '<img src="/relative.png">')).toBe(image);
  expect(source('https://example.test/article')).toBeUndefined();
  expect(source('relative.png')).toBeUndefined();
  expect(source('# Comment')).toBeUndefined();
});

it('ignores a download anchor with an image URL unless the drag contains an image', () => {
  const url = 'https://example.test/shot.png';
  const source = (html: string) => droppedImageSource({
    getData: (type: string) => type === 'text/html' ? html : url,
  } as DataTransfer);
  expect(source(`<a href="${url}" download>Download shot</a>`)).toBeUndefined();
  expect(source(`<a href="${url}" download><img src="${url}"></a>`)).toBe(url);
});

it('accepts image bytes only from its own opaque frame', async () => {
  const pending = readDroppedImage('https://example.test/shot.png?token=demo#ignored');
  const frame = document.querySelector('iframe')!;
  expect(frame.getAttribute('sandbox')).toBe('allow-scripts');
  const src = new URL(frame.src);
  expect(src.searchParams.get('origin')).toBe('https://example.test');
  expect(decodeURIComponent(src.hash.slice(1))).toBe('https://example.test/shot.png?token=demo');
  const blob = new Blob(['image bytes'], { type: 'image/png' });
  window.dispatchEvent(new MessageEvent('message', { source: window, origin: 'null', data: blob }));
  window.dispatchEvent(new MessageEvent('message', { source: frame.contentWindow, origin: src.origin, data: blob }));
  expect(frame.isConnected).toBe(true);
  window.dispatchEvent(new MessageEvent('message', { source: frame.contentWindow, origin: 'null', data: blob }));
  await expect(pending).resolves.toMatchObject({ type: 'image/png', size: blob.size });
  expect(frame.isConnected).toBe(false);
});

it('cleans up after an invalid reply or a frame that never replies', async () => {
  vi.useFakeTimers();
  const pending = readDroppedImage('https://example.test/shot.png');
  const frame = document.querySelector('iframe')!;
  window.dispatchEvent(new MessageEvent('message', { source: frame.contentWindow, origin: 'null', data: new Blob(['html'], { type: 'text/html' }) }));
  await expect(pending).rejects.toThrow('Could not read the dropped image');
  const timedOut = expect(readDroppedImage('https://example.test/shot.png')).rejects.toThrow('Could not read the dropped image');
  await vi.advanceTimersByTimeAsync(10_000);
  await timedOut;
  expect(document.querySelector('iframe')).toBeNull();
});

it('rejects invalid embedded data and URLs with credentials', async () => {
  await expect(readDroppedImage('data:text/html;base64,eA==')).rejects.toThrow('Unsupported');
  await expect(readDroppedImage('data:image/png;base64,')).rejects.toThrow('Invalid image size');
  await expect(readDroppedImage('https://user@example.test/shot.png')).rejects.toThrow('Unsupported');
});
