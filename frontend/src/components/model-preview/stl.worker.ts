import { parseStl } from './parseStl';

export type StlResult = { positions: Float32Array<ArrayBuffer> } | { error: string };

self.onmessage = ({ data }: MessageEvent<ArrayBuffer>) => {
  let positions: Float32Array<ArrayBuffer>;
  try {
    positions = parseStl(data);
  } catch (error) {
    self.postMessage({ error: error instanceof RangeError ? 'This file is not a complete STL.' : (error as Error).message });
    return;
  }
  self.postMessage({ positions }, { transfer: [positions.buffer] });
};
