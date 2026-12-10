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
