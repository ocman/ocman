import { expect, it } from 'vitest';
import { parseStl } from './parseStl';
import { MAX_STL_BYTES } from './limits';

const text = (value: string) => new TextEncoder().encode(value).buffer;
const plate = 'solid plate\nfacet normal 0 0 1\nouter loop\nvertex 0 0 0\nvertex 4 0 0\nvertex 0 2 0\nendloop\nendfacet\nendsolid plate\n';
const centered = [-0.5, -0.25, 0, 0.5, -0.25, 0, -0.5, 0.25, 0];

function binary(count: number, size = 84 + 50 * count) {
  const bytes = new ArrayBuffer(size);
  const view = new DataView(bytes);
  view.setUint32(80, count, true);
  if (size >= 134) {
    view.setFloat32(108, 4, true);
    view.setFloat32(124, 2, true);
  }
  return bytes;
}

it('centers ASCII and binary STL at a unitless scale, including binary starting with solid', () => {
  expect(Array.from(parseStl(text(plate)))).toEqual(centered);
  const bytes = binary(1);
  new Uint8Array(bytes).set(new TextEncoder().encode('solid binary'));
  expect(Array.from(parseStl(bytes))).toEqual(centered);
});

it('rejects truncated binary, empty meshes, and non-finite vertex data', () => {
  expect(() => parseStl(binary(80, 134))).toThrow('not a complete STL');
  expect(() => parseStl(binary(0))).toThrow('does not contain valid triangles');
  expect(() => parseStl(text('solid empty\nendsolid empty'))).toThrow('not a complete STL');
  const bad = binary(1);
  new DataView(bad).setFloat32(108, Infinity, true);
  expect(() => parseStl(bad)).toThrow('does not contain valid triangles');
});

it('rejects files and binary face counts above the preview budgets', () => {
  expect(() => parseStl(new ArrayBuffer(MAX_STL_BYTES + 1))).toThrow('preview limit');
  expect(() => parseStl(binary(300_001))).toThrow('too many triangles');
});
