// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { mountStlScene } from './stlScene';

const gpu = vi.hoisted(() => ({
  render: vi.fn(), setSize: vi.fn(), setPixelRatio: vi.fn(), dispose: vi.fn(), forceContextLoss: vi.fn(),
}));
vi.mock('three', async (importOriginal) => ({
  ...await importOriginal<typeof import('three')>(),
  WebGLRenderer: class { domElement = document.createElement('canvas'); constructor() { Object.assign(this, gpu); } },
}));

afterEach(() => { vi.unstubAllGlobals(); vi.clearAllMocks(); });

it('draws at the viewport size, resets the camera and releases graphics resources on close', () => {
  let resize!: () => void;
  const disconnect = vi.fn();
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: () => void) { resize = callback; }
    observe() {}
    disconnect = disconnect;
  });
  const host = document.createElement('div');
  const lost = vi.fn();
  const view = mountStlScene(host, new Float32Array([0, 0, 0, 1, 0, 0, 0, 1, 0]), lost);
  resize();
  expect(gpu.render).not.toHaveBeenCalled();
  Object.defineProperties(host, { clientWidth: { value: 320 }, clientHeight: { value: 240 } });
  resize();
  expect(gpu.setSize).toHaveBeenLastCalledWith(320, 240, false);
  expect(gpu.render).toHaveBeenCalled();
  resize();
  gpu.render.mockClear();
  view.reset();
  expect(gpu.render).toHaveBeenCalled();
  const canvas = host.querySelector('canvas')!;
  expect(canvas.tabIndex).toBe(0);
  const camera = gpu.render.mock.lastCall?.[1];
  const start = camera.position.clone();
  canvas.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', cancelable: true }));
  const orbit = camera.position.clone();
  expect(orbit.distanceTo(start)).toBeGreaterThan(0.1);
  expect(orbit.length()).toBeCloseTo(start.length());
  canvas.dispatchEvent(new KeyboardEvent('keydown', { key: '+', cancelable: true }));
  expect(camera.position.length()).toBeLessThan(orbit.length());
  canvas.dispatchEvent(new KeyboardEvent('keydown', { key: '-', cancelable: true }));
  expect(camera.position.length()).toBeCloseTo(orbit.length());
  canvas.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', cancelable: true }));
  expect(camera.position.distanceTo(start)).toBeCloseTo(0);
  canvas.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', cancelable: true }));
  expect(camera.position.distanceTo(start)).toBeGreaterThan(0.1);
  canvas.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', cancelable: true }));
  expect(camera.position.distanceTo(start)).toBeCloseTo(0);
  for (const options of [{ key: 'Tab' }, { key: 'ArrowLeft', metaKey: true }]) {
    const event = new KeyboardEvent('keydown', { ...options, cancelable: true });
    canvas.dispatchEvent(event);
    expect(event.defaultPrevented).toBe(false);
    expect(camera.position.distanceTo(start)).toBeCloseTo(0);
  }
  host.querySelector('canvas')?.dispatchEvent(new Event('webglcontextlost'));
  expect(lost).toHaveBeenCalledOnce();
  view.dispose();
  expect(disconnect).toHaveBeenCalledOnce();
  expect(gpu.dispose).toHaveBeenCalledOnce();
  expect(gpu.forceContextLoss).toHaveBeenCalledOnce();
  expect(host.querySelector('canvas')).toBeNull();
});

it('releases the partial renderer when attaching the canvas fails', () => {
  vi.stubGlobal('ResizeObserver', class { disconnect() {} });
  const host = document.createElement('div');
  vi.spyOn(host, 'append').mockImplementation(() => { throw new Error('View detached'); });
  expect(() => mountStlScene(host, new Float32Array(9), vi.fn())).toThrow('View detached');
  expect(gpu.dispose).toHaveBeenCalledOnce();
  expect(host.querySelector('canvas')).toBeNull();
});
