import { useEffect, useRef, useState } from 'react';
import { Button } from '../Control';
import { InlineAlert } from '../InlineAlert';
import { LoadingState } from '../LoadingState';
import { MAX_STL_BYTES } from './limits';
import { mountStlScene } from './stlScene';
import StlWorker from './stl.worker?worker';
import type { StlResult } from './stl.worker';
import styles from './StlViewer.module.css';

async function readStl(url: string, signal: AbortSignal) {
  const file = new URL(url, window.location.href);
  if (file.origin !== window.location.origin) throw new Error('STL preview requires an Ocman file.');
  const response = await fetch(file, { signal, redirect: 'error' });
  if (!response.ok || !response.body) throw new Error(`Could not load STL (HTTP ${response.status}).`);
  const tooLarge = () => new Error('STL exceeds the 16 MiB preview limit.');
  if (Number(response.headers.get('Content-Length')) > MAX_STL_BYTES) {
    await response.body.cancel();
    throw tooLarge();
  }
  const reader = response.body.getReader();
  const chunks: Uint8Array<ArrayBuffer>[] = [];
  let length = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      length += value.byteLength;
      if (length > MAX_STL_BYTES) {
        await reader.cancel();
        throw tooLarge();
      }
      chunks.push(value);
    }
  } finally {
    reader.releaseLock();
  }
  const bytes = new Uint8Array(length);
  let offset = 0;
  for (const chunk of chunks) {
    bytes.set(chunk, offset);
    offset += chunk.byteLength;
  }
  return bytes.buffer;
}

export function StlViewer({ url, name }: { url: string; name: string }) {
  const host = useRef<HTMLDivElement>(null);
  const reset = useRef<() => void>(null);
  const [status, setStatus] = useState<{ error: string } | 'loading' | 'ready'>('loading');

  useEffect(() => {
    const target = host.current;
    if (!target) return;
    const request = new AbortController();
    let worker: Worker | undefined;
    let scene: ReturnType<typeof mountStlScene> | undefined;
    const stop = () => {
      window.clearTimeout(timeout);
      request.abort();
      worker?.terminate();
      worker = undefined;
    };
    const fail = (error: string) => {
      if (request.signal.aborted) return;
      stop();
      setStatus({ error });
    };
    const timeout = window.setTimeout(() => fail('STL preview timed out.'), 20_000);

    void readStl(url, request.signal).then(bytes => {
      if (request.signal.aborted) return;
      worker = new StlWorker();
      worker.onerror = () => fail('Could not start the STL parser.');
      worker.onmessage = ({ data }: MessageEvent<StlResult>) => {
        if (request.signal.aborted) return;
        if ('error' in data) { fail(data.error); return; }
        try {
          scene = mountStlScene(target, data.positions, () => setStatus({ error: 'WebGL context was lost.' }));
          reset.current = scene.reset;
          stop();
          setStatus('ready');
        } catch {
          fail('Could not render STL. WebGL 2 may be unavailable.');
        }
      };
      worker.postMessage(bytes, [bytes]);
    }).catch(error => fail(error instanceof Error ? error.message : 'Could not load STL.'));

    return () => {
      stop();
      reset.current = null;
      scene?.dispose();
    };
  }, [url]);

  return <section className={styles.viewer} aria-label={`3D preview of ${name}`}>
    {status === 'loading' && <LoadingState>Loading STL…</LoadingState>}
    {typeof status === 'object' && <InlineAlert>{status.error} Download the file to view it.</InlineAlert>}
    <div className={styles.canvas} ref={host} hidden={status !== 'ready'} />
    {status === 'ready' && <>
      <small>Focus the model and use arrow keys to rotate, + and − to zoom.</small>
      <Button size="small" onClick={() => reset.current?.()}>Reset view</Button>
    </>}
  </section>;
}
