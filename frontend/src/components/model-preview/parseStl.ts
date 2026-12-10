import { STLLoader } from 'three/addons/loaders/STLLoader.js';
import { MAX_STL_BYTES } from './limits';

const MAX_TRIANGLES = 300_000;

export function parseStl(bytes: ArrayBuffer): Float32Array<ArrayBuffer> {
  if (bytes.byteLength > MAX_STL_BYTES) throw new Error('STL exceeds the 16 MiB preview limit.');
  const binaryCount = bytes.byteLength >= 84 ? new DataView(bytes).getUint32(80, true) : 0;
  if (84 + binaryCount * 50 === bytes.byteLength) {
    if (binaryCount > MAX_TRIANGLES) throw new Error('STL has too many triangles to preview.');
  } else {
    // Ensure the loader takes its ASCII path rather than trusting a binary face count.
    const header = new TextDecoder('windows-1252').decode(bytes.slice(0, 10));
    if (bytes.byteLength < 84 || !/^.{0,4}solid[\t\r\n ]/s.test(header)) {
      throw new Error('This file is not a complete STL.');
    }
  }

  const geometry = new STLLoader().parse(bytes);
  const positions = geometry.getAttribute('position').array as Float32Array<ArrayBuffer>;
  if (!positions.length || positions.length % 9 !== 0 || !positions.every(Number.isFinite)) {
    throw new Error('STL does not contain valid triangles.');
  }
  if (positions.length / 9 > MAX_TRIANGLES) throw new Error('STL has too many triangles to preview.');

  // STL is unitless. Center and normalize before sending positions to the GPU.
  const min = [Infinity, Infinity, Infinity];
  const max = [-Infinity, -Infinity, -Infinity];
  for (let i = 0; i < positions.length; i++) {
    const axis = i % 3;
    min[axis] = Math.min(min[axis], positions[i]);
    max[axis] = Math.max(max[axis], positions[i]);
  }
  const span = Math.max(...max.map((v, axis) => v - min[axis]));
  if (!span) throw new Error('STL does not contain valid triangles.');
  const center = max.map((v, axis) => (v + min[axis]) / 2);
  for (let i = 0; i < positions.length; i++) positions[i] = (positions[i] - center[i % 3]) / span;
  return positions;
}
